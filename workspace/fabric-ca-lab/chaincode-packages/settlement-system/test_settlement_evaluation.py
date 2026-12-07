import unittest

from settlement_cascade_prototype import Account, Order
from settlement_evaluation import (
    compare_models,
    exact_optimum_snapshot,
    simulate_cascade,
    simulate_deferred_net,
    simulate_gross_fifo_bypass,
)


class EvaluationTests(unittest.TestCase):
    def test_cascade_offsets_cycle_that_gross_cannot_start(self):
        orders = [
            Order("P1", "A", "B", 100, deadline=1600, sequence=1, release_time=1000),
            Order("P2", "B", "C", 80, deadline=1600, sequence=2, release_time=1000),
            Order("P3", "C", "A", 60, deadline=1600, sequence=3, release_time=1000),
        ]
        accounts = {
            "A": Account(50),
            "B": Account(10),
            "C": Account(10),
        }

        gross = simulate_gross_fifo_bypass(orders, accounts, [1100])
        deferred = simulate_deferred_net(orders, accounts, [1100])
        cascade = simulate_cascade(orders, accounts, [1100])

        self.assertEqual(gross.settled_count, 0)
        self.assertEqual(deferred.settled_count, 3)
        self.assertEqual(cascade.settled_count, 3)
        self.assertEqual(cascade.settled_value, 240)
        self.assertEqual(cascade.peak_net_liquidity, 40)
        self.assertEqual(cascade.mean_settlement_delay, 100)
        self.assertEqual(cascade.p95_settlement_delay, 100)

    def test_compare_models_includes_ablations(self):
        orders = [
            Order("P1", "A", "B", 100, priority=1, deadline=3000, sequence=1),
            Order("P2", "B", "A", 70, priority=2, deadline=2000, sequence=2),
            Order("P3", "A", "C", 60, priority=2, deadline=2500, sequence=3),
        ]
        accounts = {"A": Account(20), "B": Account(80), "C": Account(0)}

        results = compare_models(orders, accounts, [100])

        self.assertEqual(
            set(results),
            {
                "gross_fifo_bypass",
                "deferred_net",
                "cascade",
                "cascade_no_partial",
                "cascade_no_bilateral",
            },
        )
        self.assertEqual(results["cascade"].settled_count, 2)
        self.assertEqual(results["cascade"].remaining_ids, ["P1"])

    def test_exact_optimum_maximizes_settled_value(self):
        orders = [
            Order("P1", "A", "B", 100, sequence=1),
            Order("P2", "B", "A", 90, sequence=2),
            Order("P3", "A", "C", 100, sequence=3),
        ]
        accounts = {"A": Account(20), "B": Account(20), "C": Account(0)}

        self.assertEqual(exact_optimum_snapshot(orders, accounts), ["P1", "P2"])

    def test_deadline_breach_and_delay_metrics(self):
        orders = [
            Order(
                "P1", "A", "B", 100,
                deadline=1600, sequence=1, release_time=1000, urgent=True,
            )
        ]
        accounts = {"A": Account(0), "B": Account(0)}

        result = simulate_cascade(orders, accounts, [1600])

        self.assertEqual(result.settled_count, 0)
        self.assertEqual(result.deadline_breach_count, 1)
        self.assertEqual(result.deadline_breach_percent, 100)
        self.assertIsNone(result.mean_settlement_delay)


if __name__ == "__main__":
    unittest.main()
