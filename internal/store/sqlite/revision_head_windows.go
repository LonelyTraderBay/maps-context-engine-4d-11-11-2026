package sqlite

import (
	"bytes"
	"context"
	"crypto/sha1" // Only the width of the supported Git object ID.
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/model"
	"github.com/LonelyTraderBay/maps-context-engine-4d-11-11-2026/internal/store/sqlite/index"
)

const windowsRevisionHeadName = "revision-head.json"
const windowsRevisionHeadLimit = 4096
const windowsRevisionSealName = "sealed.json"
const windowsRevisionPublishedName = "published.json"
const windowsRevisionDraftName = "draft.json"
const windowsRevisionGCName = "revision-gc.json"

// windowsRevisionHead is the small, owner-protected publication pointer. The
// referenced database is immutable; it never supplies its own expected proof.
type windowsRevisionHead struct {
	Version            int                    `json:"version"`
	Installation       string                 `json:"installation"`
	Worktree           string                 `json:"worktree"`
	Profile            string                 `json:"profile"`
	Policy             string                 `json:"policy"`
	PolicyEpoch        int64                  `json:"policy_epoch"`
	Revision           string                 `json:"revision"`
	Generation         string                 `json:"generation"`
	Binding            string                 `json:"binding"`
	ProofRoot          string                 `json:"proof_root"`
	DatabaseSize       int64                  `json:"database_size"`
	CatalogIncarnation string                 `json:"catalog_incarnation"`
	IndexIncarnation   string                 `json:"index_incarnation"`
	BindingRevision    int64                  `json:"binding_revision"`
	ConfigDigest       string                 `json:"config_digest"`
	Manifest           index.RevisionManifest `json:"manifest"`
	ParentBinding      string                 `json:"parent_binding,omitempty"`
}

func validWindowsRevisionOID(revision string) bool {
	if len(revision) != 2*sha1.Size || revision != strings.ToLower(revision) {
		return false
	}
	_, err := hex.DecodeString(revision)
	return err == nil
}

func (h windowsRevisionHead) validIdentity() bool {
	return h.Version == 1 && model.ValidUUID(h.Installation) && model.ValidUUID(h.Worktree) &&
		model.ValidDigest(h.Profile) && model.ValidDigest(h.Policy) && h.PolicyEpoch > 0 && h.PolicyEpoch < 1<<53 &&
		validWindowsRevisionOID(h.Revision) && model.ValidDigest(h.Binding) &&
		model.ValidUUID(h.CatalogIncarnation) && model.ValidUUID(h.IndexIncarnation) &&
		h.BindingRevision > 0 && h.BindingRevision < 1<<53 && model.ValidDigest(h.ConfigDigest) &&
		(h.ParentBinding == "" || model.ValidDigest(h.ParentBinding) && h.ParentBinding != h.Binding)
}

func (h windowsRevisionHead) valid() bool {
	return h.validIdentity() && model.ValidUUID(h.Generation) && model.ValidDigest(h.ProofRoot) &&
		h.DatabaseSize >= 100 && h.DatabaseSize < math.MaxInt64 &&
		model.ValidDigest(h.Manifest.Digest) && h.Manifest.Entries >= 0 && h.Manifest.SourceFiles >= 0 &&
		h.Manifest.SourceFiles <= h.Manifest.Entries && h.Manifest.SourceBytes >= 0
}

func (h windowsRevisionHead) validDraft() bool {
	if !h.validIdentity() || h.Generation != "" || h.ProofRoot != "" || h.DatabaseSize != 0 || h.Manifest != (index.RevisionManifest{}) {
		return false
	}
	digest := h.Binding
	h.Binding = ""
	return digest == h.draftDigest()
}

func (h windowsRevisionHead) draftDigest() string {
	h.ParentBinding = ""
	raw, _ := json.Marshal(h) // The draft contains only scalars and a scalar manifest.
	return windowsBytesDigest(raw)
}

// readRevisionHead returns an empty digest only when no publication exists.
// The caller supplies the currently authorized profile and holds its lease.
func (j windowsMaintenanceFiles) readRevisionHead(ctx context.Context, profile string) (windowsRevisionHead, string, error) {
	return j.readRevisionRecord(ctx, windowsRevisionHeadName, profile)
}

func (j windowsMaintenanceFiles) readRevisionRecord(ctx context.Context, name, profile string) (_ windowsRevisionHead, _ string, resultErr error) {
	if !model.ValidUUID(j.scope) || !model.ValidDigest(profile) {
		return windowsRevisionHead{}, "", ErrProfileInput
	}
	dir, err := j.directory(ctx)
	if err != nil {
		return windowsRevisionHead{}, "", err
	}
	defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
	raw, present, err := j.readEntryLimit(ctx, dir, name, windowsRevisionHeadLimit)
	if err != nil || !present {
		return windowsRevisionHead{}, "", err
	}
	if _, err := model.DecodeIdentityJSON(raw, windowsRevisionHeadLimit); err != nil {
		return windowsRevisionHead{}, "", errors.Join(ErrStoreRecoveryRequired, err)
	}
	var record windowsRevisionHead
	if err := json.Unmarshal(raw, &record); err != nil {
		return windowsRevisionHead{}, "", errors.Join(ErrStoreRecoveryRequired, err)
	}
	canonical, err := json.Marshal(record)
	valid := record.valid()
	if name == windowsRevisionDraftName || name == windowsRevisionGCName {
		valid = record.validDraft()
	}
	if err != nil || !valid || !bytes.Equal(raw, canonical) {
		return windowsRevisionHead{}, "", errors.Join(ErrStoreRecoveryRequired, err)
	}
	if record.Installation != j.profile || record.Worktree != j.scope || record.Profile != profile {
		return windowsRevisionHead{}, "", ErrProfileDenied
	}
	digest := sha256.Sum256(raw)
	return record, hex.EncodeToString(digest[:]), nil
}

// writeRevisionHead is the final small switch. Its caller holds the writer
// lease and keeps the verified candidate pinned. If publishing returns after
// an uncertain switch, callers reconcile the head before retrying.
func (j windowsMaintenanceFiles) writeRevisionHead(ctx context.Context, expected string, next windowsRevisionHead,
	authorize func(context.Context) error, boundary func(string)) (resultErr error) {
	if ctx == nil || authorize == nil || !next.valid() || next.Installation != j.profile || next.Worktree != j.scope ||
		expected != "" && !model.ValidDigest(expected) {
		return ErrProfileInput
	}
	if err := authorize(ctx); err != nil {
		return err
	}
	if _, before, err := j.readRevisionHead(ctx, next.Profile); err != nil || before != expected {
		if err != nil {
			return err
		}
		return ErrStateChanged
	}
	raw, err := json.Marshal(next)
	if err != nil || len(raw) > windowsRevisionHeadLimit {
		return errors.Join(ErrProfileInput, err)
	}
	dir, err := j.directory(ctx)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
	descriptor, err := j.acl.descriptor()
	if err != nil {
		return err
	}
	if err := authorize(ctx); err != nil {
		return err
	}
	if err := j.publishChecked(ctx, dir, descriptor, windowsRevisionHeadName, raw, expected != "", authorize, boundary); err != nil {
		return errors.Join(ErrStoreRecoveryRequired, err)
	}
	if err := authorize(ctx); err != nil {
		return errors.Join(ErrStoreRecoveryRequired, err)
	}
	return nil
}
