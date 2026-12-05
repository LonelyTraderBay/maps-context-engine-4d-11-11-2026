import { useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react';
import type { CSSProperties, FormEvent } from 'react';
import { createExplorerClient, ExplorerRequestError } from '../api/client.ts';
import { readPinnedSource, sourceKey } from '../api/source.ts';
import type { FileRef, GraphNode, ScopeVector, StatusData } from '../index.ts';
import { verifyScopeDigest } from '../index.ts';
import { GraphPane } from './GraphPane.tsx';
import { DirectoryPane } from './DirectoryPane.tsx';
import { FlowRootSearch } from './FlowRootSearch.tsx';
import { emptyGraph, extendNeighborhood, groupVariableEdges, hardNodes, loadDirectory, loadGraph, loadNeighborhood, readExactSymbol } from './map.ts';
import type { DirectoryEntry, DisplayEdge, RelationDirection, RelationFilter } from './map.ts';
import { selectionReducer, initialSelection, rebindGraphChoice, retainGraphChoice, sharedGraphAuthority } from './selection.ts';
import type { SelectionAction } from './selection.ts';
import { explain, SourcePane } from './SourcePane.tsx';
import { Splitter } from './Splitter.tsx';
import { PreviewPanel } from '../features/preview/PreviewPanel.tsx';
import { ManualMappings } from '../features/preview/ManualMappings.tsx';
import { SelectionContext } from './SelectionContext.tsx';
import { selectionLocator } from './context_locator.ts';
import type { PreviewSelection } from '../features/preview/pairing.ts';
import { FlowPanel } from '../features/flow/FlowPanel.tsx';
import type { FlowSelection } from '../features/flow/data.ts';

const workspacePollMs = 2000;
const watchAuthorityNotice = 'Phạm vi hoặc quyền đọc đã thay đổi. Hãy chọn lại ký hiệu trong index hiện tại.';
type PreparedGraphSource = { key: string; content: string };

function invalidatesWatchScope(reason: ExplorerRequestError): boolean {
  return reason.status === 401 || ['CURSOR_INVALID', 'SNAPSHOT_EXPIRED', 'STORE_REPLACED'].includes(reason.code);
}

function Binding({ status, scope }: { status: StatusData | null; scope: ScopeVector | null }) {
  const member = scope?.members[0] ?? status?.registered_scopes[0];
  return <dl className="binding" aria-label="Phạm vi workspace">
    <div><dt>Worktree</dt><dd title={member?.worktree_id}>{member?.worktree_id.slice(0, 8) ?? '—'}</dd></div>
    <div><dt>Profile</dt><dd title={member?.profile_id ?? undefined}>{member?.profile_id?.slice(0, 8) ?? '—'}</dd></div>
    <div><dt>Generation</dt><dd title={scope?.members[0]?.generation_id}>{scope?.members[0]?.generation_id.slice(0, 8) ?? '—'}</dd></div>
  </dl>;
}

export function App() {
  const [client] = useState(createExplorerClient);
  const [connected, setConnected] = useState(false);
  const [code, setCode] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [watchSelectionNotice, setWatchSelectionNotice] = useState<string | null>(null);
  const [workspace, setWorkspace] = useState<StatusData | null>(null);
  const [scope, setScope] = useState<ScopeVector | null>(null);
  const [graph, setGraph] = useState(emptyGraph);
  const [browsing, setBrowsing] = useState(false);
  const [directory, setDirectory] = useState('');
  const [fileFocus, setFileFocus] = useState<FileRef | null>(null);
  const [findingFlow, setFindingFlow] = useState(false);
  const [neighborhood, setNeighborhood] = useState<{ root: GraphNode; direction: RelationDirection; filter: RelationFilter } | null>(null);
  const [edgeChoice, setEdgeChoice] = useState<{ edge: DisplayEdge; source: number; traceNode: string | null } | null>(null);
  const [width, setWidth] = useState(45);
  const [preview, setPreview] = useState(false);
  const [flow, setFlow] = useState<{ scope: string; root: GraphNode } | null>(null);
  const [previewBookmark, setPreviewBookmark] = useState<{ scope: string; node: string | null } | null>(null);
  const [manualMappings, setManualMappings] = useState(false);
  const [selection, setSelection] = useState(initialSelection);
  const latestSelection = useRef(initialSelection);
  const [preparedSource, setPreparedSource] = useState<{ selectionID: string; content: string } | null>(null);
  const [preparedGraphSource, setPreparedGraphSource] = useState<PreparedGraphSource | null>(null);
  const work = useRef<AbortController | null>(null);
  const graphReady = useRef(false);
  const pollError = useRef<string | null>(null);
  const flowButton = useRef<HTMLButtonElement | null>(null);
  const selectionOrder = useRef(0);

  const dispatch = useCallback((action: SelectionAction) => {
    // Keep user actions visible to the running Watch poll before React paints.
    latestSelection.current = selectionReducer(latestSelection.current, action);
    setSelection(latestSelection.current);
  }, []);

  function beginSelection() {
    const revision = ++selectionOrder.current;
    return () => revision === selectionOrder.current;
  }

  function manualSelection(action: SelectionAction) {
    selectionOrder.current++;
    setWatchSelectionNotice(null);
    setPreparedSource(null);
    setPreparedGraphSource(null);
    setEdgeChoice(null);
    dispatch(action);
  }

  useEffect(() => () => work.current?.abort(), []);

  const endSession = useCallback((message: string) => {
    work.current?.abort();
    work.current = null;
    graphReady.current = false;
    pollError.current = null;
    selectionOrder.current++;
    client.disconnect();
    setConnected(false);
    setPreview(false);
    setFlow(null);
    setPreviewBookmark(null);
    setManualMappings(false);
    setBusy(false);
    setError(message);
    setWatchSelectionNotice(null);
    setWorkspace(null);
    setScope(null);
    setGraph(emptyGraph);
    setBrowsing(false);
    setDirectory('');
    setFileFocus(null);
    setFindingFlow(false);
    setNeighborhood(null);
    setEdgeChoice(null);
    setPreparedSource(null);
    setPreparedGraphSource(null);
    dispatch({ type: 'scope', digest: null });
  }, [client, dispatch]);

  const sessionError = useCallback((reason: unknown) => {
    if (reason instanceof ExplorerRequestError && reason.status === 401) {
      endSession('Phiên Explorer đã hết hạn. Mở phiên mới từ terminal để tiếp tục.');
    }
  }, [endSession]);

  function begin(showProgress = true): AbortController {
    work.current?.abort();
    const job = new AbortController();
    work.current = job;
    if (showProgress) {
      pollError.current = null;
      setBusy(true);
      setError(null);
      setWatchSelectionNotice(null);
    }
    return job;
  }

  function finish(job: AbortController) {
    if (work.current !== job) return;
    work.current = null;
    setBusy(false);
  }

  function fromPreview(value: PreviewSelection, content: string | null) {
    if (value.scopeDigest !== scope?.vector_digest) return;
    const node = value.graphNode;
    if (!graph.nodes.some(item => item.node_id === node.node_id)) {
      if (busy || graph.nodes.length >= hardNodes) {
        setError('Anchor đã khớp nguồn. Đồ thị đang tải hoặc đã đầy.');
        return;
      }
      setGraph(current => current.nodes.some(item => item.node_id === node.node_id) ? current :
        { ...current, nodes: [...current.nodes, node] });
    }
    setError(null);
    setEdgeChoice(null);
    setPreparedGraphSource(null);
    setPreparedSource(content === null ? null : { selectionID: value.selectionID, content });
    dispatch({ type: 'preview', node: node.node_id, value });
  }

  function openFlow(root: GraphNode, currentScope: ScopeVector) {
    selectionOrder.current++;
    if (preview) setPreviewBookmark({ scope: currentScope.vector_digest, node: chosen?.node ?? null });
    setPreview(false);
    setFlow({ scope: currentScope.vector_digest, root });
    dispatch({ type: 'pane', value: 'right' });
  }

  function closeFlow() {
    selectionOrder.current++;
    setFlow(null);
    requestAnimationFrame(() => flowButton.current?.focus());
  }

  function returnToPreview() {
    if (!scope || previewBookmark?.scope !== scope.vector_digest || !client.previewEnabled()) return;
    const target = previewBookmark.node;
    closeFlow();
    setPreviewBookmark(null);
    if (target && graph.nodes.some(item => item.node_id === target)) manualSelection({ type: 'choose', node: target });
    setPreview(true);
    dispatch({ type: 'pane', value: 'right' });
  }

  function fromFlow(value: FlowSelection) {
    if (!scope || flow?.scope !== scope.vector_digest) return;
    if (!graph.nodes.some(item => item.node_id === value.node.node_id)) {
      if (busy || graph.nodes.length >= hardNodes) {
        setError('Đã khớp nguồn của bước flow. Đồ thị đang tải hoặc đã đầy.');
        return;
      }
      setGraph(current => current.nodes.some(item => item.node_id === value.node.node_id) ? current :
        { ...current, nodes: [...current.nodes, value.node] });
    }
    setError(null);
    setEdgeChoice(null);
    setPreparedSource(null);
    setPreparedGraphSource({ key: scope.vector_digest + sourceKey(value.source), content: value.content });
    dispatch({ type: 'choose', node: value.node.node_id });
    dispatch({ type: 'mapping-range', node: value.node.node_id, source: value.source });
  }

  function discardScopeSelections() {
    selectionOrder.current++;
    setPreparedSource(null);
    setPreparedGraphSource(null);
    setFlow(null);
    setPreviewBookmark(null);
    setEdgeChoice(null);
  }

  function closeWatchScope(message: string) {
    if (latestSelection.current.position !== -1) setWatchSelectionNotice(message);
    discardScopeSelections();
    dispatch({ type: 'scope', digest: null });
    graphReady.current = false;
    setScope(null);
    setGraph(emptyGraph);
    setFileFocus(null);
    setNeighborhood(null);
    setFindingFlow(false);
    setPreview(false);
  }

  async function observeWorkspace(job: AbortController) {
    const response = await client.workspace(job.signal);
    const next = response.scope ?? null;
    if (!response.data) throw new Error('Thông tin workspace chưa khả dụng.');
    if (next) await verifyScopeDigest(next, 32768);
    job.signal.throwIfAborted();
    return { status: response.data, next };
  }

  async function readWorkspace(job: AbortController) {
    discardScopeSelections();
    const { status, next } = await observeWorkspace(job);
    graphReady.current = false;
    setWorkspace(status);
    setScope(next);
    dispatch({ type: 'scope', digest: next?.vector_digest ?? null });
    setGraph(emptyGraph);
    setFileFocus(null);
    setNeighborhood(null);
    setFindingFlow(false);
    setBrowsing(false);
    if (next && status.index_state === 'published') {
      const page = await loadGraph(client, next, job.signal, emptyGraph, setGraph);
      job.signal.throwIfAborted();
      setGraph(page);
      setBrowsing(page.coverage?.gaps.some(gap => gap.code === 'GRAPH_PROJECTION_LIMIT') ?? false);
    }
    graphReady.current = true;
  }

  function failed(job: AbortController, reason: unknown) {
    if (job.signal.aborted) return;
    setError(explain(reason));
    sessionError(reason);
  }

  async function connect(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !/^[A-Za-z0-9_-]{43}$/.test(code.trim())) return;
    const job = begin();
    const submitted = code.trim();
    let authenticated = false;
    setCode('');
    try {
      await client.connect(submitted, job.signal);
      authenticated = true;
      setConnected(true);
      await readWorkspace(job);
    } catch (reason) {
      if (authenticated) failed(job, reason);
      else if (!job.signal.aborted && reason instanceof ExplorerRequestError && reason.status === 401) {
        setError(reason.code === 'AUTH_EXPIRED' ? 'Mã đã hết hạn. Mở phiên Explorer mới từ terminal.' :
          'Mã không hợp lệ hoặc đã dùng. Kiểm tra mã trong terminal.');
      } else if (!job.signal.aborted) setError(explain(reason));
    } finally {
      finish(job);
    }
  }

  async function refresh() {
    const job = begin();
    try {
      await readWorkspace(job);
    } catch (reason) {
      failed(job, reason);
    } finally {
      finish(job);
    }
  }

  async function more() {
    if (!scope || !graph.cursor || busy) return;
    const job = begin();
    try {
      const page = await loadGraph(client, scope, job.signal, graph, undefined, fileFocus ?? undefined);
      job.signal.throwIfAborted();
      setGraph(page);
    } catch (reason) {
      failed(job, reason);
    } finally {
      finish(job);
    }
  }

  async function focusFile(entry: DirectoryEntry) {
    const member = scope?.members[0];
    if (!scope || !member || !entry.content_hash || busy) return;
    const file: FileRef = { kind: 'file', path: entry.path, content_hash: entry.content_hash,
      worktree_id: member.worktree_id, profile_id: member.profile_id, generation_id: member.generation_id };
    const job = begin();
    try {
      const page = await loadGraph(client, scope, job.signal, emptyGraph, undefined, file);
      const root = page.nodes.find(node => node.ref.kind === 'file' && node.ref.path === file.path);
      if (!root) throw new Error('Đồ thị không chứa tệp đã chọn.');
      job.signal.throwIfAborted();
      discardScopeSelections();
      setPreview(false);
      setGraph(page);
      setFileFocus(file);
      setNeighborhood(null);
      setBrowsing(false);
      dispatch({ type: 'clear' });
      dispatch({ type: 'choose', node: root.node_id });
      dispatch({ type: 'detail', value: 'source' });
    } catch (reason) {
      failed(job, reason);
    } finally {
      finish(job);
    }
  }

  async function showOverview() {
    if (!scope || busy) return;
    if (!fileFocus && !neighborhood) {
      setBrowsing(false);
      return;
    }
    const job = begin();
    try {
      const page = await loadGraph(client, scope, job.signal);
      job.signal.throwIfAborted();
      discardScopeSelections();
      setGraph(page);
      setFileFocus(null);
      setNeighborhood(null);
      setBrowsing(false);
      dispatch({ type: 'clear' });
    } catch (reason) {
      failed(job, reason);
    } finally {
      finish(job);
    }
  }

  const chosen = selection.history[selection.position];
  const traceNode = edgeChoice ? edgeChoice.traceNode : chosen?.node ?? null;
  const node = graph.nodes.find(item => item.node_id === chosen?.node) ?? null;
  const displayEdges = useMemo(() => groupVariableEdges(graph.edges), [graph.edges]);

  async function openNeighborhood(root: GraphNode, direction: RelationDirection, filter: RelationFilter,
    expand = false) {
    if (!scope || busy || root.ref.kind !== 'symbol') return;
    const job = begin();
    try {
      const depth = !expand && root.kind === 'route' ? 4 : 2;
      const page = await loadNeighborhood(client, scope, root.ref, direction, filter, depth, job.signal);
      if (!page.nodes.some(item => item.node_id === root.node_id)) throw new Error('Không tìm thấy điểm bắt đầu trong snapshot.');
      const next = expand ? extendNeighborhood(graph, page) : page;
      job.signal.throwIfAborted();
      discardScopeSelections();
      setPreview(false);
      setGraph(next);
      setFileFocus(null);
      setFindingFlow(false);
      setBrowsing(false);
      setNeighborhood(expand && neighborhood ? neighborhood : { root, direction, filter });
      if (!expand) dispatch({ type: 'clear' });
      dispatch({ type: 'choose', node: root.node_id });
      dispatch({ type: 'detail', value: 'source' });
    } catch (reason) {
      failed(job, reason);
    } finally {
      finish(job);
    }
  }

  function chooseGraphNode(id: string) {
    manualSelection({ type: 'choose', node: id });
    if (neighborhood) {
      dispatch({ type: 'detail', value: 'source' });
      dispatch({ type: 'pane', value: 'right' });
    }
  }

  function chooseGraphEdge(id: string) {
    const edge = displayEdges.find(item => item.edge_id === id);
    if (!edge?.evidence_refs.some(evidence => evidence.source_refs.length > 0)) return;
    manualSelection({ type: 'choose', node: edge.from_node_id });
    setEdgeChoice({ edge, source: 0, traceNode });
    setPreview(false);
    setFlow(null);
    dispatch({ type: 'detail', value: 'source' });
    dispatch({ type: 'pane', value: 'right' });
  }

  const pollWorkspace = useEffectEvent(async () => {
    if (work.current || document.hidden) return;
    const job = begin(false);
    const authorityChanged = (next: ScopeVector | null) =>
      scope?.kind === 'single' && next?.kind === 'single' && scope.vector_digest !== next.vector_digest &&
      !sharedGraphAuthority(scope, next);
    try {
      const { status, next } = await observeWorkspace(job);
      const currentViewReady = graphReady.current || fileFocus !== null || neighborhood !== null;
      if (currentViewReady && next?.vector_digest === scope?.vector_digest && status.index_state === workspace?.index_state) {
        const resolved = pollError.current;
        if (resolved !== null) setError(current => current === resolved ? null : current);
        pollError.current = null;
        return;
      }
      const lostAuthority = authorityChanged(next);
      if (lostAuthority) closeWatchScope(watchAuthorityNotice);
      let page = next && status.index_state === 'published' ? await loadGraph(client, next, job.signal) : emptyGraph;
      job.signal.throwIfAborted();
      let retain;
      let selectionNotice = null;
      let verifiedSource: PreparedGraphSource | null = null;
      async function confirmScopeAfterDenial() {
        const observed = await observeWorkspace(job);
        if (observed.next?.vector_digest === next?.vector_digest && observed.status.index_state === status.index_state) return true;
        if (authorityChanged(observed.next)) closeWatchScope(watchAuthorityNotice);
        return false;
      }
      while (next && status.index_state === 'published') {
        const current = latestSelection.current;
        const choice = current.history[current.position];
        const previousNode = graph.nodes.find(item => item.node_id === choice?.node) ?? null;
        retain = retainGraphChoice(scope, next, choice, previousNode, page.nodes);
        if (retain) {
          const retainedNodeID = retain.node;
          const ref = page.nodes.find(item => item.node_id === retainedNodeID)?.source_refs[retain.source];
          let content;
          try {
            if (ref) content = await readPinnedSource(client, next, ref, job.signal);
          } catch (reason) {
            job.signal.throwIfAborted();
            if (reason instanceof ExplorerRequestError) {
              if (invalidatesWatchScope(reason)) throw reason;
              if (reason.status === 403 && !await confirmScopeAfterDenial()) return;
            }
          }
          const latest = latestSelection.current;
          if (choice !== latest.history[latest.position]) continue;
          if (ref && content !== undefined) {
            verifiedSource = { key: next.vector_digest + sourceKey(ref), content };
          } else {
            retain = undefined;
            selectionNotice = 'Chưa xác minh được nguồn của ký hiệu.';
          }
          break;
        }
        const target = rebindGraphChoice(scope, next, choice, previousNode);
        if (!target) break;
        const inOverview = page.nodes.some(item => item.ref.kind === 'symbol' && item.ref.symbol_id === target.ref.symbol_id);
        const terminal = page.cursor === null && page.pendingNodes === 0 && !page.viewportFull &&
          !page.coverage?.gaps.some(gap => gap.code === 'GRAPH_PROJECTION_LIMIT');
        const complete = terminal && page.coverage?.status === 'supported_scope_complete';
        if (complete || inOverview || page.nodes.length >= hardNodes) {
          selectionNotice = complete && !inOverview ? 'Ký hiệu không còn trong chỉ mục.' : 'Chưa xác minh được ký hiệu.';
          break;
        }
        let exact;
        let fileAbsent = false;
        let denied = false;
        const absentFromInventory = async () => {
          const parent = target.path.slice(0, Math.max(0, target.path.lastIndexOf('/')));
          const { listing, complete: inventoryComplete } = await loadDirectory(client, next, parent, null, job.signal);
          return inventoryComplete && !listing.entries.some(entry => entry.path === target.path);
        };
        try {
          if (terminal) {
            fileAbsent = await absentFromInventory().catch(reason => {
              job.signal.throwIfAborted();
              if (reason instanceof ExplorerRequestError && (invalidatesWatchScope(reason) || reason.status === 403)) throw reason;
              return false;
            });
          }
          if (!fileAbsent) {
            try {
              exact = await readExactSymbol(client, next, target.ref, target.serviceID, job.signal);
            } catch (reason) {
              // The exact graph query currently returns INVALID_ARGUMENT for a missing symbol.
              if (!(reason instanceof ExplorerRequestError && reason.status === 400 && reason.code === 'INVALID_ARGUMENT')) throw reason;
            }
            if (!terminal && !exact) fileAbsent = await absentFromInventory();
          }
        } catch (reason) {
          // Scope and session failures invalidate more than the selected symbol.
          if (reason instanceof ExplorerRequestError) {
            if (invalidatesWatchScope(reason)) throw reason;
            denied = reason.status === 403;
          }
        }
        job.signal.throwIfAborted();
        if (denied && !await confirmScopeAfterDenial()) return;
        const latest = latestSelection.current;
        if (choice !== latest.history[latest.position]) continue;
        if (exact && !page.nodes.some(item => item.node_id === exact.node_id) &&
            retainGraphChoice(scope, next, choice, previousNode, [exact])) {
          page = { ...page, nodes: [...page.nodes, exact] };
          continue;
        }
        selectionNotice = fileAbsent ? 'Ký hiệu không còn trong chỉ mục.' : 'Chưa xác minh được ký hiệu.';
        break;
      }
      discardScopeSelections();
      setPreparedGraphSource(verifiedSource);
      setPreview(false);
      setWorkspace(status);
      setScope(next);
      setGraph(page);
      setFileFocus(null);
      setNeighborhood(null);
      setFindingFlow(false);
      setBrowsing(Boolean(next && (browsing || fileFocus || page.coverage?.gaps.some(gap => gap.code === 'GRAPH_PROJECTION_LIMIT'))));
      setError(null);
      setWatchSelectionNotice(current => selectionNotice ?? (lostAuthority || !scope ? current : null));
      pollError.current = null;
      dispatch({ type: 'scope', digest: next?.vector_digest ?? null, ...(retain ? { retain } : {}) });
      graphReady.current = true;
    } catch (reason) {
      if (job.signal.aborted) return;
      if (reason instanceof ExplorerRequestError && reason.status === 403) {
        endSession(explain(reason));
      } else {
        if (reason instanceof ExplorerRequestError && reason.status !== 401 && invalidatesWatchScope(reason)) {
          closeWatchScope('Chưa xác minh được ký hiệu vì snapshot không còn hợp lệ.');
        }
        pollError.current = explain(reason);
        failed(job, reason);
      }
    } finally {
      finish(job);
    }
  });

  useEffect(() => {
    if (!connected) return;
    let stopped = false;
    let timer: number;
    const check = async () => {
      await pollWorkspace();
      if (!stopped) timer = window.setTimeout(check, workspacePollMs);
    };
    timer = window.setTimeout(check, workspacePollMs);
    return () => { stopped = true; window.clearTimeout(timer); };
  }, [connected]);

  const selectedSource = chosen?.mappingSource ?? chosen?.preview?.match.source_refs[0] ?? node?.source_refs[chosen?.source ?? 0];
  const exactFlow = scope && flow?.scope === scope.vector_digest ? flow : null;
  const graphSource = selectedSource && scope && preparedGraphSource?.key === scope.vector_digest + sourceKey(selectedSource)
    ? preparedGraphSource.content : null;
  const contextLocator = node && scope ? selectionLocator(node.ref, scope, selectedSource) : null;
  const edgeEndpoints = edgeChoice ? [edgeChoice.edge.from_node_id, edgeChoice.edge.to_node_id]
    .map(id => graph.nodes.find(item => item.node_id === id)?.label || id) : undefined;
  const relations = useMemo(() => node ? graph.edges.filter(edge =>
    edge.from_node_id === node.node_id || edge.to_node_id === node.node_id) : [], [graph.edges, node]);
  const statusText = !connected ? 'Ngắt kết nối' : busy ? 'Đang tải' :
    workspace?.index_state === 'missing' ? 'Thiếu index' : graph.coverage?.status === 'partial' ? 'Index một phần' :
      workspace?.index_state === 'published' ? 'Đã lập chỉ mục' : 'Đã kết nối';

  return <main className="explorer" onKeyDown={event => {
    if (connected && event.key === 'Escape' && !(event.target instanceof HTMLInputElement) && chosen) {
      manualSelection({ type: 'clear' });
    }
  }}>
    <header className="toolbar">
      <div className="brand">
        <span className="brand-mark" aria-hidden="true"><i /><i /><i /></span>
        <div><p>Maps Context Engine</p><h1>Explorer</h1></div>
      </div>
      {connected && <Binding status={workspace} scope={scope} />}
      <div className="toolbar__actions">
        <span className={'status-mark' + (graph.coverage?.status === 'partial' ? ' status-mark--partial' :
          connected ? ' status-mark--online' : '')} role="status">{statusText}</span>
        {connected && <button className="quiet-button" type="button" disabled={busy} onClick={() => void refresh()}>Tải lại</button>}
        {connected && scope && workspace?.index_state === 'published' &&
          <button className="quiet-button" type="button" aria-pressed={findingFlow} disabled={busy} onClick={() => {
            setError(null);
            setFindingFlow(value => !value);
            dispatch({ type: 'pane', value: 'graph' });
          }}>Tìm luồng</button>}
        {connected && scope && client.previewEnabled() &&
          <button className="quiet-button" type="button" onClick={() => {
            if (exactFlow) closeFlow();
            setPreview(true);
            dispatch({ type: 'pane', value: 'right' });
          }}>Preview</button>}
        {connected && scope && node && (client.flowEnabled() || client.observedFlowEnabled()) &&
          (node.ref.kind === 'symbol' || node.ref.kind === 'entity') &&
          <button className="quiet-button" ref={flowButton} type="button"
            aria-pressed={exactFlow !== null && exactFlow.root.node_id === node.node_id}
            onClick={() => openFlow(node, scope)}>Flow backend</button>}
        {connected && client.recordsEnabled() &&
          <button className="quiet-button" type="button" aria-pressed={manualMappings}
            onClick={() => { setManualMappings(value => !value); dispatch({ type: 'pane', value: 'right' }); }}>Hồ sơ mapping</button>}
      </div>
    </header>
    {!connected ? <div className="connect">
      <form className="connect-card" onSubmit={event => void connect(event)}>
        <h2>Kết nối workspace</h2>
        <p>Nhập mã dùng một lần từ terminal đang chạy Explorer.</p>
        <label htmlFor="bootstrap-code">Mã bootstrap</label>
        <input id="bootstrap-code" type="password" autoComplete="off" spellCheck={false}
          value={code} onChange={event => setCode(event.currentTarget.value)} maxLength={64} required />
        <button className="primary-button" type="submit" disabled={busy || !/^[A-Za-z0-9_-]{43}$/.test(code.trim())}>
          {busy ? 'Đang kết nối…' : 'Kết nối'}
        </button>
        {error && <p className="notice notice--error" role="alert">{error}</p>}
      </form>
    </div> : <>
      <div className="workspace-bar">
        <div className="history" aria-label="Lịch sử lựa chọn">
          <button className="icon-button" type="button" aria-label="Lựa chọn trước" disabled={selection.position <= 0}
            onClick={() => manualSelection({ type: 'history', delta: -1 })}>←</button>
          <button className="icon-button" type="button" aria-label="Lựa chọn sau"
            disabled={selection.position + 1 >= selection.history.length}
            onClick={() => manualSelection({ type: 'history', delta: 1 })}>→</button>
        </div>
        <span className="workspace-bar__label">{node ? node.label || node.kind : 'Workspace đã chọn'}</span>
        <nav className="segmented compact-switch" aria-label="Chọn khung">
          <button type="button" aria-pressed={selection.compactPane === 'graph'}
            onClick={() => dispatch({ type: 'pane', value: 'graph' })}>Đồ thị</button>
          <button type="button" aria-pressed={selection.compactPane === 'right'}
            onClick={() => dispatch({ type: 'pane', value: 'right' })}>{exactFlow ? 'Flow và nguồn' : 'Nguồn'}</button>
        </nav>
      </div>
      {watchSelectionNotice && !chosen && <p className="notice notice--partial" role="status">{watchSelectionNotice}</p>}
      <div className="workspace" data-pane={selection.compactPane}
        style={{ '--graph-share': width + '%' } as CSSProperties}>
        {findingFlow && scope ? <FlowRootSearch key={scope.vector_digest}
          client={client} scope={scope} busy={busy} graphError={error} onSessionError={sessionError}
          onClose={() => { setError(null); setFindingFlow(false); }}
          onOpen={root => void openNeighborhood(root, 'outgoing', 'functional')} />
        : browsing && scope ? <DirectoryPane key={scope.vector_digest + ':' + directory}
          client={client} scope={scope} directory={directory} onDirectory={path => { if (!busy) setDirectory(path); }}
          onFile={entry => void focusFile(entry)} onOverview={() => void showOverview()} busy={busy}
          graphError={error} onSessionError={sessionError} />
          : <GraphPane key={neighborhood?.root.node_id ?? fileFocus?.path ?? ''} graph={graph} scope={scope?.vector_digest ?? null} busy={busy}
            displayEdges={displayEdges}
            error={error} hasIndex={workspace?.index_state === 'published'} filePath={fileFocus?.path}
            onBrowse={scope && workspace?.index_state === 'published' ? () => setBrowsing(true) : undefined}
            selected={chosen?.node ?? null} selectedEdge={edgeChoice?.edge.edge_id ?? null}
            traceNode={traceNode}
            onChoose={chooseGraphNode} onChooseEdge={chooseGraphEdge}
            neighborhood={neighborhood ? {
              id: neighborhood.root.node_id, label: neighborhood.root.label,
              direction: neighborhood.direction, filter: neighborhood.filter,
              change: (direction, filter) => void openNeighborhood(neighborhood.root, direction, filter),
            } : undefined}
            onFocus={node?.ref.kind === 'symbol' && !browsing ?
              () => void openNeighborhood(node, 'outgoing', 'functional') : undefined}
            onImpact={node?.ref.kind === 'symbol' && !browsing && !edgeChoice ?
              () => void openNeighborhood(node, 'incoming', 'impact') : undefined}
            onExpand={neighborhood && node?.ref.kind === 'symbol' ?
              () => void openNeighborhood(node, neighborhood.direction, neighborhood.filter, true) : undefined}
            onMore={() => void more()} />}
        <Splitter value={width} onChange={setWidth} />
        <div className="workspace-right">
          {exactFlow && scope && <FlowPanel key={scope.vector_digest + exactFlow.root.node_id}
            client={client} root={exactFlow.root} scope={scope} visible={graph.nodes} selected={node}
            beginSelection={beginSelection} onSelect={fromFlow} onClose={closeFlow} onSessionError={sessionError}
            {...(previewBookmark?.scope === scope.vector_digest ? { onReturnToPreview: returnToPreview } : {})} />}
          {preview && scope && client.previewEnabled() &&
            <PreviewPanel key={scope.vector_digest} client={client} scope={scope} close={() => setPreview(false)}
              onSelect={fromPreview} beginSelection={beginSelection} graphNode={node}
              onSource={(node, source) => {
                setPreparedSource(null);
                dispatch({ type: 'mapping-range', node, source });
              }} />}
          {manualMappings && client.recordsEnabled() &&
            <ManualMappings client={client} scope={scope} node={node} source={selectedSource} onChanged={refresh} onSessionError={sessionError} />}
          <SourcePane client={client} scope={scope} node={node} edge={edgeChoice?.edge} edgeEndpoints={edgeEndpoints}
            sourceIndex={edgeChoice?.source ?? chosen?.source ?? 0}
            detail={selection.detail} edges={relations}
            onRange={index => edgeChoice ? setEdgeChoice({ ...edgeChoice, source: index }) : manualSelection({ type: 'range', index })}
            onDetail={value => dispatch({ type: 'detail', value })}
            preparedSource={edgeChoice ? null : graphSource ??
              (preparedSource && preparedSource.selectionID === chosen?.preview?.selectionID ? preparedSource.content : null)}
            onSessionError={sessionError} {...(chosen?.preview ? { preview: chosen.preview } : {})}
            {...(chosen?.mappingSource ? { mappingSource: chosen.mappingSource } : {})} />
          {node && !edgeChoice && scope && client.contextEnabled() &&
            <SelectionContext key={scope.vector_digest + node.node_id + JSON.stringify(selectedSource ?? null)}
              client={client} scope={scope} locator={contextLocator} source={selectedSource} onSessionError={sessionError} />}
        </div>
      </div>
    </>}
  </main>;
}
