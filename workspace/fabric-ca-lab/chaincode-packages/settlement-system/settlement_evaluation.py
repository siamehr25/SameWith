"""Offline evaluation models for thesis stage 13.

The same order stream and initial accounts are cloned for every model:

- gross FIFO-with-bypass (Satna-like baseline);
- deferred multilateral net settlement (Paya-like baseline);
- the proposed cascade;
- cascade ablations without partial removal or bilateral offsetting;
- an exact brute-force optimum for small snapshots, used as an offline
  ILP-equivalent upper bound rather than chaincode logic.

This module measures algorithm behaviour only. Fabric throughput, endorsement
latency and MVCC conflicts require a live Fabric network benchmark.
"""

from __future__ import annotations

import copy
import math
from dataclasses import dataclass
from itertools import combinations

from settlement_cascade_prototype import (
    Account,
    Order,
    feasible,
    net_outflows,
    run_settlement_cycle,
    settle_atomically,
    submit_urgent,
)


@dataclass
class SimulationResult:
    model: str
    settled_ids: list[str]
    remaining_ids: list[str]
    settled_count: int
    settled_value: int
    settled_count_percent: float
    settled_value_percent: float
    mean_settlement_delay: float | None
    p95_settlement_delay: float | None
    max_settlement_delay: int | None
    urgent_mean_delay: float | None
    urgent_p95_delay: float | None
    normal_mean_delay: float | None
    normal_p95_delay: float | None
    deadline_breach_count: int
    deadline_breach_percent: float
    peak_queue_length: int
    gridlock_cycles: int
    peak_net_liquidity: int
    liquidity_turnover: float | None
    final_intraday_credit_used: int


class _LiquidityTracker:
    """Tracks cumulative net debit positions after each settlement batch."""

    def __init__(self) -> None:
        self.net_position: dict[str, int] = {}
        self.peak = 0

    def record_batch(self, orders: list[Order]) -> None:
        for bank, net in net_outflows(orders).items():
            self.net_position[bank] = self.net_position.get(bank, 0) + net
        current = sum(max(0, net) for net in self.net_position.values())
        self.peak = max(self.peak, current)


def _clone(
    orders: list[Order], accounts: dict[str, Account]
) -> tuple[list[Order], dict[str, Account]]:
    return copy.deepcopy(orders), copy.deepcopy(accounts)


def _queued_released(orders: list[Order], at_time: int) -> list[Order]:
    return [
        order
        for order in orders
        if order.status == "QUEUED" and order.release_time <= at_time
    ]


def _percentile(values: list[int], percentile: float) -> float | None:
    if not values:
        return None
    ordered = sorted(values)
    rank = max(1, math.ceil(percentile * len(ordered)))
    return float(ordered[rank - 1])


def _mean(values: list[int]) -> float | None:
    return sum(values) / len(values) if values else None


def _result(
    model: str,
    orders: list[Order],
    accounts: dict[str, Account],
    final_time: int,
    peak_queue_length: int,
    gridlock_cycles: int,
    peak_net_liquidity: int,
) -> SimulationResult:
    settled = [order for order in orders if order.status == "SETTLED"]
    remaining = [order for order in orders if order.status != "SETTLED"]
    total_value = sum(order.amount for order in orders)
    settled_value = sum(order.amount for order in settled)
    delays = [
        int(order.settled_at - order.release_time)
        for order in settled
        if order.settled_at is not None
    ]
    urgent_delays = [
        int(order.settled_at - order.release_time)
        for order in settled
        if order.urgent and order.settled_at is not None
    ]
    normal_delays = [
        int(order.settled_at - order.release_time)
        for order in settled
        if not order.urgent and order.settled_at is not None
    ]
    breaches = [
        order
        for order in orders
        if order.deadline_breached
        or (order.settled_at is not None and order.settled_at > order.deadline)
        or (order.status != "SETTLED" and order.deadline <= final_time)
    ]
    return SimulationResult(
        model=model,
        settled_ids=[order.order_id for order in settled],
        remaining_ids=[order.order_id for order in remaining],
        settled_count=len(settled),
        settled_value=settled_value,
        settled_count_percent=(100 * len(settled) / len(orders) if orders else 0.0),
        settled_value_percent=(100 * settled_value / total_value if total_value else 0.0),
        mean_settlement_delay=_mean(delays),
        p95_settlement_delay=_percentile(delays, 0.95),
        max_settlement_delay=max(delays) if delays else None,
        urgent_mean_delay=_mean(urgent_delays),
        urgent_p95_delay=_percentile(urgent_delays, 0.95),
        normal_mean_delay=_mean(normal_delays),
        normal_p95_delay=_percentile(normal_delays, 0.95),
        deadline_breach_count=len(breaches),
        deadline_breach_percent=(100 * len(breaches) / len(orders) if orders else 0.0),
        peak_queue_length=peak_queue_length,
        gridlock_cycles=gridlock_cycles,
        peak_net_liquidity=peak_net_liquidity,
        liquidity_turnover=(
            settled_value / peak_net_liquidity if peak_net_liquidity > 0 else None
        ),
        final_intraday_credit_used=sum(
            account.intraday_credit_used for account in accounts.values()
        ),
    )


def simulate_gross_fifo_bypass(
    orders: list[Order],
    accounts: dict[str, Account],
    cycle_times: list[int],
) -> SimulationResult:
    """Settle feasible single orders gross; blocked orders may be bypassed."""
    orders, accounts = _clone(orders, accounts)
    tracker = _LiquidityTracker()
    peak_queue = 0
    gridlock_cycles = 0
    event_times = sorted(set(cycle_times) | {order.release_time for order in orders})

    for at_time in event_times:
        queued = sorted(
            _queued_released(orders, at_time),
            key=lambda order: (order.sequence, order.order_id),
        )
        peak_queue = max(peak_queue, len(queued))
        progress = False
        changed = True
        while changed:
            changed = False
            for order in list(queued):
                if order.status != "QUEUED":
                    continue
                if feasible([order], accounts):
                    settle_atomically([order], accounts, settled_at=at_time)
                    tracker.record_batch([order])
                    progress = True
                    changed = True
        if at_time in cycle_times and queued and not progress:
            gridlock_cycles += 1

    final_time = max(event_times, default=0)
    return _result(
        "gross_fifo_bypass", orders, accounts, final_time,
        peak_queue, gridlock_cycles, tracker.peak,
    )


def simulate_deferred_net(
    orders: list[Order],
    accounts: dict[str, Account],
    cycle_times: list[int],
) -> SimulationResult:
    """At each cycle, settle the whole released queue net or settle none."""
    orders, accounts = _clone(orders, accounts)
    tracker = _LiquidityTracker()
    peak_queue = 0
    gridlock_cycles = 0

    for at_time in sorted(cycle_times):
        queued = _queued_released(orders, at_time)
        peak_queue = max(peak_queue, len(queued))
        if not queued:
            continue
        if feasible(queued, accounts):
            settle_atomically(queued, accounts, settled_at=at_time)
            tracker.record_batch(queued)
        else:
            gridlock_cycles += 1

    return _result(
        "deferred_net", orders, accounts, max(cycle_times, default=0),
        peak_queue, gridlock_cycles, tracker.peak,
    )


def simulate_cascade(
    orders: list[Order],
    accounts: dict[str, Account],
    cycle_times: list[int],
    *,
    model: str = "cascade",
    max_removals: int = 1000,
    max_iterations: int = 100,
    near_deadline_window: int = 60,
    deadline_safety_margin: int = 30,
    enable_partial_removal: bool = True,
    enable_bilateral: bool = True,
) -> SimulationResult:
    orders, accounts = _clone(orders, accounts)
    tracker = _LiquidityTracker()
    peak_queue = 0
    gridlock_cycles = 0
    orders_by_id = {order.order_id: order for order in orders}
    cycle_time_set = set(cycle_times)
    event_times = sorted(cycle_time_set | {order.release_time for order in orders})
    last_cycle_time = 0

    for at_time in event_times:
        # Feasible urgent orders settle gross at release, before any cycle
        # scheduled for the same timestamp.
        for order in sorted(
            _queued_released(orders, at_time),
            key=lambda item: (item.sequence, item.order_id),
        ):
            if order.release_time == at_time and submit_urgent(order, accounts, at_time):
                tracker.record_batch([order])

        queued = _queued_released(orders, at_time)
        peak_queue = max(peak_queue, len(queued))
        if at_time not in cycle_time_set or not queued:
            continue

        before = {order.order_id for order in orders if order.status == "SETTLED"}
        result = run_settlement_cycle(
            [order.order_id for order in queued],
            orders_by_id,
            accounts,
            cycle_time=at_time,
            last_cycle_time=last_cycle_time,
            max_removals=max_removals,
            max_iterations=max_iterations,
            near_deadline_window=near_deadline_window,
            deadline_safety_margin=deadline_safety_margin,
            enable_partial_removal=enable_partial_removal,
            enable_bilateral=enable_bilateral,
        )
        last_cycle_time = at_time
        newly_settled = [
            orders_by_id[order_id]
            for order_id in result.settled
            if order_id not in before
        ]
        if newly_settled:
            tracker.record_batch(newly_settled)
        else:
            gridlock_cycles += 1

    return _result(
        model, orders, accounts, max(event_times, default=0),
        peak_queue, gridlock_cycles, tracker.peak,
    )


def exact_optimum_snapshot(
    orders: list[Order],
    accounts: dict[str, Account],
    *,
    max_orders: int = 22,
) -> list[str]:
    """Exact offline upper bound by brute force; not for chaincode use."""
    if len(orders) > max_orders:
        raise ValueError(f"exact optimum is limited to {max_orders} orders")
    best: list[Order] = []
    best_key: tuple[int, int] | None = None
    for size in range(len(orders) + 1):
        for subset in combinations(orders, size):
            candidate = list(subset)
            if not feasible(candidate, accounts):
                continue
            key = (sum(order.amount for order in candidate), len(candidate))
            if best_key is None or key > best_key or (
                key == best_key
                and [order.order_id for order in candidate]
                < [order.order_id for order in best]
            ):
                best = candidate
                best_key = key
    return [order.order_id for order in best]


def compare_models(
    orders: list[Order],
    accounts: dict[str, Account],
    cycle_times: list[int],
) -> dict[str, SimulationResult]:
    return {
        "gross_fifo_bypass": simulate_gross_fifo_bypass(orders, accounts, cycle_times),
        "deferred_net": simulate_deferred_net(orders, accounts, cycle_times),
        "cascade": simulate_cascade(orders, accounts, cycle_times),
        "cascade_no_partial": simulate_cascade(
            orders,
            accounts,
            cycle_times,
            model="cascade_no_partial",
            enable_partial_removal=False,
        ),
        "cascade_no_bilateral": simulate_cascade(
            orders,
            accounts,
            cycle_times,
            model="cascade_no_bilateral",
            enable_bilateral=False,
        ),
    }
