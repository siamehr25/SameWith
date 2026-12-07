"""تست‌های برگه اجرایی آبشار تسویه + سه تست اضافه.

اجرا:  python3 -m unittest test_settlement_cascade -v
"""

import copy
import random
import unittest

from settlement_cascade_prototype import (
    Account,
    Order,
    feasible,
    run_settlement_cycle,
)


def run(orders, accounts, **kwargs):
    return run_settlement_cycle(
        [o.order_id for o in orders],
        {o.order_id: o for o in orders},
        accounts,
        cycle_time=kwargs.pop("cycle_time", 100),
        **kwargs,
    )


class CheatsheetTests(unittest.TestCase):
    def test_1_bilateral_offsetting(self):
        orders = [Order("P1", "A", "B", 100), Order("P2", "B", "A", 70)]
        accounts = {"A": Account(50), "B": Account(0)}
        result = run(orders, accounts)
        self.assertEqual(sorted(result.settled), ["P1", "P2"])
        self.assertEqual(accounts["A"].available_balance, 20)
        self.assertEqual(accounts["B"].available_balance, 30)

    def test_2_multilateral(self):
        orders = [
            Order("P1", "A", "B", 100),
            Order("P2", "B", "C", 80),
            Order("P3", "C", "A", 60),
        ]
        accounts = {"A": Account(50), "B": Account(10), "C": Account(10)}
        result = run(orders, accounts)
        self.assertEqual(sorted(result.settled), ["P1", "P2", "P3"])
        self.assertEqual(
            [accounts[b].available_balance for b in "ABC"], [10, 30, 30]
        )

    def test_3_partial_removal(self):
        orders = [
            Order("P1", "A", "B", 100, priority=2),
            Order("P2", "B", "C", 80, priority=2),
            Order("P3", "C", "A", 60, priority=2),
            Order("P4", "A", "C", 40, priority=1),  # کم‌اولویت
        ]
        accounts = {"A": Account(50), "B": Account(10), "C": Account(10)}
        result = run(orders, accounts)
        self.assertEqual(sorted(result.settled), ["P1", "P2", "P3"])
        self.assertEqual(result.remaining, ["P4"])

    def test_4_multiple_bilateral_pairs(self):
        orders = [
            Order("P1", "A", "B", 50),
            Order("P2", "B", "A", 40),
            Order("P3", "C", "D", 70),
            Order("P4", "D", "C", 20),
        ]
        accounts = {
            "A": Account(10),
            "B": Account(0),
            "C": Account(0),
            "D": Account(0),
        }
        result = run(orders, accounts)
        self.assertEqual(sorted(result.settled), ["P1", "P2"])
        self.assertEqual(sorted(result.remaining), ["P3", "P4"])

    def test_5_reserved_inside_set_counts_outside_does_not(self):
        inside = Order("P1", "A", "B", 60, reserved_amount=30)
        accounts = {
            "A": Account(
                available_balance=20,
                reserved_balance=30,
                intraday_credit_limit=10,
            ),
            "B": Account(0),
        }
        self.assertTrue(feasible([inside], accounts))
        # همان دستور بدون رزرو داخل مجموعه شدنی نیست
        without = Order("P1", "A", "B", 60, reserved_amount=0)
        self.assertFalse(feasible([without], accounts))

    def test_6_net_debit_cap(self):
        order = Order("P1", "A", "B", 140)
        accounts = {
            "A": Account(available_balance=150, net_debit_cap=120),
            "B": Account(0),
        }
        self.assertFalse(feasible([order], accounts))

    def test_7_protected_urgent_order_stays_queued(self):
        orders = [Order("P1", "A", "B", 100, urgent=True)]
        accounts = {"A": Account(50), "B": Account(0)}
        result = run(orders, accounts)
        self.assertEqual(result.settled, [])
        self.assertEqual(result.remaining, ["P1"])
        self.assertEqual(orders[0].status, "QUEUED")

    def test_8_duplicate_snapshot_id_counted_once(self):
        order = Order("P1", "A", "B", 30)
        accounts = {"A": Account(50), "B": Account(0)}
        result = run_settlement_cycle(
            ["P1", "P1"], {"P1": order}, accounts, cycle_time=100
        )
        self.assertEqual(result.settled, ["P1"])
        self.assertEqual(accounts["A"].available_balance, 20)

    def test_9_cycle_time_regression_rejected(self):
        order = Order("P1", "A", "B", 30)
        accounts = {"A": Account(50), "B": Account(0)}
        with self.assertRaises(ValueError):
            run_settlement_cycle(
                ["P1"],
                {"P1": order},
                accounts,
                cycle_time=50,
                last_cycle_time=100,
            )
        self.assertEqual(accounts["A"].available_balance, 50)
        self.assertEqual(order.status, "QUEUED")


class ExtraTests(unittest.TestCase):
    def test_fully_reserved_low_priority_order_is_not_removed_ineffectively(self):
        # پیشنهاد نمونه اولیه برای قاعده باز برگه: حذف P3 کاملاً رزروشده
        # کسری نقدینگی A را کم نمی‌کند، پس P1 کنار می‌رود و P2+P3 تسویه می‌شوند.
        orders = [
            Order("P1", "A", "B", 100, priority=2),
            Order("P2", "B", "A", 60, priority=2),
            Order("P3", "A", "C", 40, priority=1, reserved_amount=40),
        ]
        accounts = {
            "A": Account(available_balance=0, reserved_balance=40),
            "B": Account(60),
            "C": Account(0),
        }
        result = run(orders, accounts)
        self.assertEqual(sorted(result.settled), ["P2", "P3"])
        self.assertEqual(result.remaining, ["P1"])
        self.assertEqual(accounts["A"].reserved_balance, 0)
        self.assertEqual(accounts["A"].available_balance, 60)

    def test_intraday_credit_use_and_repayment_conserves_funds(self):
        orders = [Order("P1", "A", "B", 80)]
        accounts = {
            "A": Account(available_balance=30, intraday_credit_limit=100),
            "B": Account(0),
        }
        before = sum(
            a.available_balance + a.reserved_balance - a.intraday_credit_used
            for a in accounts.values()
        )
        result = run(orders, accounts)
        self.assertEqual(result.settled, ["P1"])
        self.assertEqual(accounts["A"].available_balance, 0)
        self.assertEqual(accounts["A"].intraday_credit_used, 50)
        after = sum(
            a.available_balance + a.reserved_balance - a.intraday_credit_used
            for a in accounts.values()
        )
        self.assertEqual(before, after)

    def test_randomized_invariants_are_conserved_and_deterministic(self):
        # ۲۰۰ سناریوی قطعی با بذر ثابت: پایستگی وجوه، منفی‌نشدن حساب‌ها،
        # سازگاری رزرو باقی‌مانده و تکرارپذیری نتیجه بررسی می‌شود.
        banks = ["A", "B", "C", "D", "E"]
        for seed in range(200):
            rng = random.Random(seed)
            orders = []
            reserved = {bank: 0 for bank in banks}
            for index in range(rng.randint(1, 30)):
                sender, receiver = rng.sample(banks, 2)
                amount = rng.randint(1, 150)
                reserve = rng.choice([0, 0, 0, rng.randint(0, amount)])
                reserved[sender] += reserve
                orders.append(
                    Order(
                        f"P{index}",
                        sender,
                        receiver,
                        amount,
                        priority=rng.randint(0, 3),
                        deadline=rng.choice([90, 100, 110, 1000]),
                        sequence=index,
                        release_time=rng.choice([0, 0, 0, 101]),
                        urgent=rng.random() < 0.15,
                        reserved_amount=reserve,
                    )
                )

            accounts = {}
            for bank in banks:
                credit_limit = rng.choice([0, 0, 50, 100])
                accounts[bank] = Account(
                    available_balance=rng.randint(0, 120),
                    reserved_balance=reserved[bank],
                    intraday_credit_limit=credit_limit,
                    intraday_credit_used=(
                        rng.randint(0, credit_limit) if credit_limit else 0
                    ),
                    net_debit_cap=rng.choice([50, 100, 150, float("inf")]),
                )

            def total_funds(account_map):
                return sum(
                    account.available_balance
                    + account.reserved_balance
                    - account.intraday_credit_used
                    for account in account_map.values()
                )

            before = total_funds(accounts)
            orders_copy = copy.deepcopy(orders)
            accounts_copy = copy.deepcopy(accounts)
            kwargs = dict(
                cycle_time=100,
                last_cycle_time=90,
                max_removals=10,
                max_iterations=10,
                near_deadline_window=10,
            )
            result = run(orders, accounts, **kwargs)
            repeated = run(orders_copy, accounts_copy, **kwargs)

            with self.subTest(seed=seed):
                self.assertEqual(result, repeated)
                self.assertEqual(before, total_funds(accounts))
                self.assertEqual(len(result.settled), len(set(result.settled)))
                self.assertEqual(
                    {order.order_id for order in orders if order.status == "SETTLED"},
                    set(result.settled),
                )
                for bank, account in accounts.items():
                    self.assertGreaterEqual(account.available_balance, 0)
                    self.assertGreaterEqual(account.reserved_balance, 0)
                    self.assertGreaterEqual(account.intraday_credit_used, 0)
                    self.assertEqual(
                        account.reserved_balance,
                        sum(
                            order.reserved_amount
                            for order in orders
                            if order.sender == bank and order.status == "QUEUED"
                        ),
                    )


if __name__ == "__main__":
    unittest.main()
