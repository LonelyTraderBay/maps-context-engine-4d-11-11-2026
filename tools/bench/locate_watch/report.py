"""Summarize the six counterbalanced Explorer Watch trial receipts."""

import argparse
import json
from collections import Counter
from pathlib import Path


def summarize(runs: list[dict]) -> dict:
    if [run["group"] for run in runs] != list("ABCCBA"):
        raise ValueError("expected exactly six receipts in A-B-C-C-B-A order")
    groups = {}
    costs = {}
    fields = ("input_tokens", "output_tokens", "cached_input_tokens")
    for group in "ABC":
        pair = [run for run in runs if run["group"] == group]
        if any(type(run["passed"]) is not bool for run in pair):
            raise ValueError("passed must be a boolean")
        passed = sum(run["passed"] for run in pair)
        usage = [turn for run in pair for turn in (run.get("usage") or [])]
        complete = all(run.get("usage") and run.get("usage_complete", True) for run in pair)
        totals = {}
        for field in fields:
            valid = all(type(turn.get(field)) is int and turn[field] >= 0 for turn in usage)
            totals[field] = sum(turn[field] for turn in usage) if complete and valid else None
        counts = Counter()
        for run in pair:
            counts.update(run["tool_counts"])
        groups[group] = dict(totals, passed=passed, failed=len(pair) - passed,
                             tool_counts=dict(counts), elapsed_ms=sum(run["elapsed_ms"] for run in pair))
        tokens = [totals["input_tokens"], totals["output_tokens"]]
        costs[group] = sum(tokens) / passed if passed and None not in tokens else None

    def ratio(group):
        if costs["C"] is None or not costs[group]:
            return None
        return costs["C"] / costs[group]

    correct = groups["C"]["passed"] == 2
    used = sum(run["relation_focus"] is True and run["has_edge"] is True
               for run in runs if run["group"] == "C")
    ca = ratio("A")
    return {"groups": groups, "qualifies_correctness": correct, "relation_used_runs": used,
            "tokens_per_accepted": costs, "ratio_C_A": ca, "ratio_C_B": ratio("B"),
            "meets_pilot_token_target": correct and used == 2 and ca is not None and ca <= 0.85}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--receipts", type=Path, required=True)
    args = parser.parse_args()
    print(json.dumps(summarize(json.loads(args.receipts.read_text(encoding="utf-8-sig"))), indent=2))
