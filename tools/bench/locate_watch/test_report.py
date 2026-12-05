import unittest

from report import summarize


def synthetic():
    runs = []
    for group, tokens, passed in zip("ABCCBA", [90, 70, 80, 80, 70, 10], [True] * 5 + [False]):
        runs.append({"group": group, "passed": passed, "relation_focus": group == "C",
                     "has_edge": group == "C", "elapsed_ms": 1, "tool_counts": {},
                     "usage": [{"input_tokens": tokens - 5, "cached_input_tokens": 3, "output_tokens": 5}]})
    return runs


class ReportTest(unittest.TestCase):
    def test_report_counts_failed_usage_and_refuses_missing_or_unused_relation(self):
        runs = synthetic()
        result = summarize(runs)
        self.assertEqual(result["tokens_per_accepted"], {"A": 100, "B": 70, "C": 80})
        self.assertEqual(result["groups"]["A"]["cached_input_tokens"], 6)
        self.assertEqual(result["ratio_C_A"], 0.8)
        self.assertTrue(result["meets_pilot_token_target"])
        runs[2]["passed"] = False
        self.assertFalse(summarize(runs)["qualifies_correctness"])
        runs[2]["passed"] = True
        runs[3]["has_edge"] = False
        result = summarize(runs)
        self.assertTrue(result["qualifies_correctness"])
        self.assertEqual(result["relation_used_runs"], 1)
        self.assertFalse(result["meets_pilot_token_target"])
        runs = synthetic()
        runs[2]["usage"][0]["input_tokens"] += 10
        self.assertTrue(summarize(runs)["meets_pilot_token_target"])
        runs[2]["usage"][0]["input_tokens"] += 1
        self.assertFalse(summarize(runs)["meets_pilot_token_target"])
        runs[0]["usage"] = []
        self.assertIsNone(summarize(runs)["ratio_C_A"])
        runs = synthetic()
        runs[0]["passed"] = False
        self.assertIsNone(summarize(runs)["tokens_per_accepted"]["A"])

    def test_absent_usage_keeps_observed_fields_and_suppresses_cost(self):
        runs = synthetic()
        del runs[1]["usage"]
        result = summarize(runs)
        self.assertIsNone(result["ratio_C_B"])
        self.assertIsNone(result["groups"]["B"]["output_tokens"])
        self.assertEqual(result["ratio_C_A"], 0.8)
        runs = synthetic()
        del runs[2]["usage"][0]["cached_input_tokens"]
        result = summarize(runs)
        self.assertIsNone(result["groups"]["C"]["cached_input_tokens"])
        self.assertEqual(result["tokens_per_accepted"]["C"], 80)

    def test_requires_six_in_order(self):
        with self.assertRaises(ValueError):
            summarize(synthetic()[:-1])
        runs = synthetic()
        runs[2], runs[1] = runs[1], runs[2]
        with self.assertRaises(ValueError):
            summarize(runs)
