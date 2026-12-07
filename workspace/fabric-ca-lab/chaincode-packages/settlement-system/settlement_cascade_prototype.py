"""نمونه اولیه آبشار تسویه پایان‌نامه — پیش‌نویس کاری، نه تصمیم نهایی.

این فایل شبه‌کد برگه اجرایی آبشار تسویه
(settlement-cascade-cheatsheet-2026-12-05.md) را به کد قابل اجرا تبدیل
می‌کند تا مثال‌ها و تست‌های برگه واقعاً بررسی شوند. مدل روی حساب
موجودی (balance-based) نوشته شده، چون برگه هم همین فرض را دارد؛
تصمیم توکن‌بیس/بالانس‌بیس هنوز باز است و این کد آن را قطعی نمی‌کند.

قاعده‌ای که برگه باز گذاشته بود و اینجا به‌صورت *پیشنهاد* پیاده شده:
در حذف جزئی، دستوری که حذفش کسری بانک دارای بزرگ‌ترین کسری را کم
نمی‌کند (مثل دستور کاملاً رزروشده، وقتی قید فعال نقدینگی است) برای
حذف انتخاب نمی‌شود و دستور قابل حذف بعدی همان بانک بررسی می‌شود.
اگر هیچ حذفی کسری را کم نکند، حذف جزئی متوقف می‌شود. این قاعده هنوز
نیازمند تأیید طراحی است.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from itertools import combinations
from math import inf


@dataclass
class Account:
    available_balance: int
    reserved_balance: int = 0
    intraday_credit_limit: int = 0
    intraday_credit_used: int = 0  # فیلد پیشنهادی برگه؛ هنوز قطعی نیست
    net_debit_cap: float = inf


@dataclass
class Order:
    order_id: str
    sender: str
    receiver: str
    amount: int
    priority: int = 0  # بزرگ‌تر یعنی مهم‌تر
    deadline: int = 10**18
    sequence: int = 0
    release_time: int = 0  # دستور پیش از این زمان وارد چرخه نمی‌شود
    urgent: bool = False
    reserved_amount: int = 0  # رزرو متصل به همین دستور
    status: str = "QUEUED"
    settled_at: int | None = None
    deadline_breached: bool = False


@dataclass
class CycleResult:
    settled: list[str] = field(default_factory=list)
    remaining: list[str] = field(default_factory=list)
    deadline_fallback: list[str] = field(default_factory=list)
    deadline_breached: list[str] = field(default_factory=list)
    deadline_at_risk: list[str] = field(default_factory=list)
    iterations: int = 0


def _order_key(order: Order):
    """ترتیب قطعی برگه: اولویت نزولی، مهلت، توالی و شناسه صعودی."""
    return (-order.priority, order.deadline, order.sequence, order.order_id)


def net_outflows(orders: list[Order]) -> dict[str, int]:
    result: dict[str, int] = {}
    for order in orders:
        result[order.sender] = result.get(order.sender, 0) + order.amount
        result[order.receiver] = result.get(order.receiver, 0) - order.amount
    return result


def _reserved_in_set(orders: list[Order]) -> dict[str, int]:
    result: dict[str, int] = {}
    for order in orders:
        result[order.sender] = result.get(order.sender, 0) + order.reserved_amount
    return result


def bank_deficit(bank: str, orders: list[Order], accounts: dict[str, Account]) -> float:
    """کسری بانک: بیشینه نقض قید نقدینگی و قید سقف بدهی خالص."""
    account = accounts[bank]
    net = net_outflows(orders).get(bank, 0)
    capacity = (
        account.available_balance
        + _reserved_in_set(orders).get(bank, 0)
        + (account.intraday_credit_limit - account.intraday_credit_used)
    )
    return max(net - capacity, net - account.net_debit_cap, 0)


def feasible(orders: list[Order], accounts: dict[str, Account]) -> bool:
    banks = {o.sender for o in orders} | {o.receiver for o in orders}
    return all(bank_deficit(bank, orders, accounts) == 0 for bank in banks)


def settle_atomically(
    orders: list[Order],
    accounts: dict[str, Account],
    settled_at: int | None = None,
) -> None:
    """به‌روزرسانی حساب‌ها طبق قرارداد پیشنهادی بخش ۵ برگه.

    فرض: هنگام ساخت رزرو، مبلغ از available_balance کم شده است.
    """
    if not feasible(orders, accounts):
        raise ValueError("مجموعه شدنی نیست؛ تسویه اتمیک انجام نشد")
    nets = net_outflows(orders)
    reserved = _reserved_in_set(orders)
    for bank, net in nets.items():
        account = accounts[bank]
        own_funds = account.available_balance + reserved.get(bank, 0)
        account.reserved_balance -= reserved.get(bank, 0)
        if net >= 0:
            if net <= own_funds:
                account.available_balance = own_funds - net
            else:
                account.available_balance = 0
                account.intraday_credit_used += net - own_funds
        else:
            inflow = -net
            repaid = min(account.intraday_credit_used, inflow)
            account.intraday_credit_used -= repaid
            account.available_balance = own_funds + (inflow - repaid)
    for order in orders:
        order.status = "SETTLED"
        order.settled_at = settled_at
        if settled_at is not None and settled_at > order.deadline:
            order.deadline_breached = True


def submit_urgent(
    order: Order,
    accounts: dict[str, Account],
    submitted_at: int,
) -> bool:
    """تسویه ناخالص فوری؛ اگر شدنی نباشد دستور در صف می‌ماند."""
    if not order.urgent or order.status != "QUEUED":
        return False
    if not feasible([order], accounts):
        return False
    settle_atomically([order], accounts, settled_at=submitted_at)
    return True


def _is_protected(order: Order, cycle_time: int, near_deadline_window: int) -> bool:
    return order.urgent or order.deadline - cycle_time <= near_deadline_window


def _partial_removal(
    candidate: list[Order],
    accounts: dict[str, Account],
    cycle_time: int,
    max_removals: int,
    near_deadline_window: int,
) -> list[Order]:
    """حذف جزئی: کم‌اولویت‌ترین دستور خروجی بانک دارای بزرگ‌ترین کسری.

    پیشنهاد این نمونه: حذفی که کسری آن بانک را کم نمی‌کند انتخاب
    نمی‌شود (دستور کاملاً رزروشده وقتی قید فعال نقدینگی است).
    """
    candidate = list(candidate)
    removals = 0
    while candidate and not feasible(candidate, accounts) and removals < max_removals:
        banks = {o.sender for o in candidate} | {o.receiver for o in candidate}
        # بزرگ‌ترین کسری؛ تساوی با شناسه بانک شکسته می‌شود
        bank = min(banks, key=lambda b: (-bank_deficit(b, candidate, accounts), b))
        deficit = bank_deficit(bank, candidate, accounts)
        if deficit == 0:
            break
        removable = sorted(
            (
                o
                for o in candidate
                if o.sender == bank
                and not _is_protected(o, cycle_time, near_deadline_window)
            ),
            key=_order_key,
            reverse=True,  # کم‌اولویت‌ترین اول
        )
        chosen = None
        for order in removable:
            trial = [o for o in candidate if o is not order]
            if bank_deficit(bank, trial, accounts) < deficit:
                chosen = order
                break
        if chosen is None:
            break
        candidate.remove(chosen)  # لغو نمی‌شود؛ در صف می‌ماند
        removals += 1
    return candidate


def run_settlement_cycle(
    snapshot_ids: list[str],
    orders_by_id: dict[str, Order],
    accounts: dict[str, Account],
    cycle_time: int,
    last_cycle_time: int = 0,
    max_removals: int = 10,
    max_iterations: int = 10,
    near_deadline_window: int = 0,
    deadline_safety_margin: int = 0,
    enable_partial_removal: bool = True,
    enable_bilateral: bool = True,
    enable_deadline_fallback: bool = True,
) -> CycleResult:
    """چرخه تسویه: همه-یا-هیچ چندجانبه، حذف جزئی، بعد دوجانبه روی باقی‌مانده."""
    if cycle_time < last_cycle_time:
        raise ValueError("cycleTime از lastCycleTime کوچک‌تر است؛ چرخه رد شد")

    # شناسه تکراری فقط یک‌بار شمرده می‌شود
    seen: set[str] = set()
    remaining: list[Order] = []
    for order_id in snapshot_ids:
        if order_id in seen:
            continue
        seen.add(order_id)
        order = orders_by_id[order_id]
        if order.status == "QUEUED" and order.release_time <= cycle_time:
            remaining.append(order)
    remaining.sort(key=_order_key)

    settled: list[str] = []
    deadline_fallback: list[str] = []
    deadline_breached: list[str] = []
    deadline_at_risk: list[str] = []
    iterations = 0
    effective_max_removals = max_removals if enable_partial_removal else 0
    for _ in range(max_iterations):
        if not remaining:
            break
        iterations += 1

        candidate = _partial_removal(
            remaining,
            accounts,
            cycle_time,
            effective_max_removals,
            near_deadline_window,
        )
        if candidate and feasible(candidate, accounts):
            settle_atomically(candidate, accounts, settled_at=cycle_time)
            settled.extend(o.order_id for o in candidate)
            done = {o.order_id for o in candidate}
            remaining = [o for o in remaining if o.order_id not in done]
            continue

        bilateral_progress = False
        if enable_bilateral:
            banks = sorted({o.sender for o in remaining} | {o.receiver for o in remaining})
            for first, second in combinations(banks, 2):
                pair_orders = [
                    o
                    for o in remaining
                    if {o.sender, o.receiver} == {first, second}
                ]
                reciprocal = (
                    any(o.sender == first and o.receiver == second for o in pair_orders)
                    and any(o.sender == second and o.receiver == first for o in pair_orders)
                )
                if not reciprocal:
                    continue
                pair_candidate = _partial_removal(
                    pair_orders,
                    accounts,
                    cycle_time,
                    effective_max_removals,
                    near_deadline_window,
                )
                if pair_candidate and feasible(pair_candidate, accounts):
                    settle_atomically(pair_candidate, accounts, settled_at=cycle_time)
                    settled.extend(o.order_id for o in pair_candidate)
                    done = {o.order_id for o in pair_candidate}
                    remaining = [o for o in remaining if o.order_id not in done]
                    bilateral_progress = True

        if not bilateral_progress:
            break

    if enable_deadline_fallback:
        for order in list(remaining):
            if cycle_time + deadline_safety_margin < order.deadline:
                continue
            if feasible([order], accounts):
                settle_atomically([order], accounts, settled_at=cycle_time)
                settled.append(order.order_id)
                deadline_fallback.append(order.order_id)
                remaining.remove(order)
            elif cycle_time >= order.deadline:
                order.deadline_breached = True
                deadline_breached.append(order.order_id)
            else:
                deadline_at_risk.append(order.order_id)

    return CycleResult(
        settled=settled,
        remaining=[o.order_id for o in remaining],
        deadline_fallback=deadline_fallback,
        deadline_breached=deadline_breached,
        deadline_at_risk=deadline_at_risk,
        iterations=iterations,
    )
