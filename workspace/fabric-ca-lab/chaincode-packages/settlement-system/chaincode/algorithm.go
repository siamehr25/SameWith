package main

import (
	"container/heap"
	"sort"
)

// settlementOrder joins public payment metadata with its private details for
// the duration of one chaincode execution. It is never stored as a whole.
type settlementOrder struct {
	payment *Payment
	details *PaymentPrivateDetails
}

// compareOrderPriority is the deterministic total order used everywhere:
// tier, deadline, sequence, then payment ID.
func compareOrderPriority(left, right settlementOrder) int {
	leftPayment, rightPayment := left.payment, right.payment
	if tierRank(leftPayment.Tier) != tierRank(rightPayment.Tier) {
		if tierRank(leftPayment.Tier) < tierRank(rightPayment.Tier) {
			return -1
		}
		return 1
	}
	if leftPayment.Deadline != rightPayment.Deadline {
		if leftPayment.Deadline < rightPayment.Deadline {
			return -1
		}
		return 1
	}
	if leftPayment.Sequence != rightPayment.Sequence {
		if leftPayment.Sequence < rightPayment.Sequence {
			return -1
		}
		return 1
	}
	if leftPayment.PaymentID < rightPayment.PaymentID {
		return -1
	}
	if leftPayment.PaymentID > rightPayment.PaymentID {
		return 1
	}
	return 0
}

// orderPriorityQueue is a binary heap. It exists only in memory while a
// settlement cycle runs; the durable queue is the ledger queue index.
type orderPriorityQueue []settlementOrder

func (q orderPriorityQueue) Len() int { return len(q) }

func (q orderPriorityQueue) Less(i, j int) bool {
	return compareOrderPriority(q[i], q[j]) < 0
}

func (q orderPriorityQueue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }

func (q *orderPriorityQueue) Push(value interface{}) {
	*q = append(*q, value.(settlementOrder))
}

func (q *orderPriorityQueue) Pop() interface{} {
	old := *q
	last := len(old) - 1
	order := old[last]
	*q = old[:last]
	return order
}

func sortOrders(orders []settlementOrder) {
	queue := make(orderPriorityQueue, len(orders))
	copy(queue, orders)
	heap.Init(&queue)
	for i := range orders {
		orders[i] = heap.Pop(&queue).(settlementOrder)
	}
}

// paymentGraph is the directed weighted graph of one candidate set: banks are
// nodes and payment instructions are edges. The pair index supports bilateral
// offsetting without repeatedly scanning unrelated orders.
type paymentGraph struct {
	orders   []settlementOrder
	outgoing map[string][]settlementOrder
	incoming map[string][]settlementOrder
	pairs    map[[2]string][]settlementOrder
}

func buildPaymentGraph(orders []settlementOrder) *paymentGraph {
	graph := &paymentGraph{
		orders:   append([]settlementOrder(nil), orders...),
		outgoing: map[string][]settlementOrder{},
		incoming: map[string][]settlementOrder{},
		pairs:    map[[2]string][]settlementOrder{},
	}
	for _, order := range orders {
		payer := order.payment.PayerBankID
		payee := order.payment.PayeeBankID
		graph.outgoing[payer] = append(graph.outgoing[payer], order)
		graph.incoming[payee] = append(graph.incoming[payee], order)

		pair := [2]string{payer, payee}
		if pair[0] > pair[1] {
			pair[0], pair[1] = pair[1], pair[0]
		}
		graph.pairs[pair] = append(graph.pairs[pair], order)
	}
	return graph
}

type bankPosition struct {
	NetOutflow    int64
	ReservedInSet int64
	Capacity      int64
	Deficit       int64
}

// calculatePositions aggregates every bank in one pass over the graph edges.
// Capacity counts only reserves attached to orders inside this candidate set.
func calculatePositions(
	orders []settlementOrder,
	accounts map[string]*BankSettlementAccount,
) map[string]bankPosition {
	positions := map[string]bankPosition{}
	for _, order := range orders {
		payer := positions[order.payment.PayerBankID]
		payer.NetOutflow += order.details.Amount
		payer.ReservedInSet += order.details.ReservedAmount
		positions[order.payment.PayerBankID] = payer

		payee := positions[order.payment.PayeeBankID]
		payee.NetOutflow -= order.details.Amount
		positions[order.payment.PayeeBankID] = payee
	}

	for bankID, position := range positions {
		account := accounts[bankID]
		if account == nil {
			position.Deficit = maxMonetaryValue
			positions[bankID] = position
			continue
		}
		position.Capacity = account.AvailableBalance + position.ReservedInSet +
			(account.IntradayCreditLimit - account.IntradayCreditUsed)
		position.Deficit = maxInt64(
			0,
			position.NetOutflow-position.Capacity,
			position.NetOutflow-account.NetDebitCap,
		)
		positions[bankID] = position
	}
	return positions
}

func maxInt64(values ...int64) int64 {
	result := values[0]
	for _, value := range values[1:] {
		if value > result {
			result = value
		}
	}
	return result
}

func netOutflows(orders []settlementOrder) map[string]int64 {
	result := map[string]int64{}
	for _, order := range orders {
		result[order.payment.PayerBankID] += order.details.Amount
		result[order.payment.PayeeBankID] -= order.details.Amount
	}
	return result
}

func reservedForOrders(orders []settlementOrder) map[string]int64 {
	result := map[string]int64{}
	for _, order := range orders {
		result[order.payment.PayerBankID] += order.details.ReservedAmount
	}
	return result
}

func liquidityCapacity(
	bankID string,
	orders []settlementOrder,
	accounts map[string]*BankSettlementAccount,
) int64 {
	return calculatePositions(orders, accounts)[bankID].Capacity
}

func bankDeficit(
	bankID string,
	orders []settlementOrder,
	accounts map[string]*BankSettlementAccount,
) int64 {
	return calculatePositions(orders, accounts)[bankID].Deficit
}

func isFeasible(
	orders []settlementOrder,
	accounts map[string]*BankSettlementAccount,
) bool {
	for _, position := range calculatePositions(orders, accounts) {
		if position.Deficit > 0 {
			return false
		}
	}
	return true
}

func protectedFromRemoval(order settlementOrder, cycleTime, nearDeadlineWindow int64) bool {
	return order.payment.Tier == PaymentTierUrgent ||
		order.payment.Deadline <= cycleTime+nearDeadlineWindow
}

// reduceToFeasible implements partial removal. It never cancels an order: a
// removed order simply leaves this candidate and remains QUEUED.
func reduceToFeasible(
	orders []settlementOrder,
	accounts map[string]*BankSettlementAccount,
	cycleTime int64,
	maxRemovals int64,
) []settlementOrder {
	return reduceToFeasibleWithWindow(orders, accounts, cycleTime, maxRemovals, 60)
}

func reduceToFeasibleWithWindow(
	orders []settlementOrder,
	accounts map[string]*BankSettlementAccount,
	cycleTime int64,
	maxRemovals int64,
	nearDeadlineWindow int64,
) []settlementOrder {
	candidate, _ := reduceToFeasibleWithTrace(
		orders, accounts, cycleTime, maxRemovals, nearDeadlineWindow,
	)
	return candidate
}

func reduceToFeasibleWithTrace(
	orders []settlementOrder,
	accounts map[string]*BankSettlementAccount,
	cycleTime int64,
	maxRemovals int64,
	nearDeadlineWindow int64,
) ([]settlementOrder, []TraceRemoval) {
	candidate := append([]settlementOrder(nil), orders...)
	sortOrders(candidate)
	removals := []TraceRemoval{}

	for removalCount := int64(0); removalCount < maxRemovals && len(candidate) > 0; removalCount++ {
		positions := calculatePositions(candidate, accounts)
		bankIDs := make([]string, 0, len(positions))
		for bankID := range positions {
			bankIDs = append(bankIDs, bankID)
		}
		sort.Strings(bankIDs)

		bankWithLargestDeficit := ""
		largestDeficit := int64(0)
		for _, bankID := range bankIDs {
			deficit := positions[bankID].Deficit
			if deficit > largestDeficit {
				bankWithLargestDeficit = bankID
				largestDeficit = deficit
			}
		}
		if largestDeficit == 0 {
			break
		}

		position := positions[bankWithLargestDeficit]
		account := accounts[bankWithLargestDeficit]
		if account == nil {
			break
		}

		removed := false
		for i := len(candidate) - 1; i >= 0; i-- {
			order := candidate[i]
			if order.payment.PayerBankID != bankWithLargestDeficit ||
				protectedFromRemoval(order, cycleTime, nearDeadlineWindow) {
				continue
			}

			// Removing an outgoing order lowers net outflow by Amount and
			// lowers capacity by its in-set reserve. This formula avoids a
			// full rescan for every possible victim.
			trialNetOutflow := position.NetOutflow - order.details.Amount
			trialCapacity := position.Capacity - order.details.ReservedAmount
			trialDeficit := maxInt64(
				0,
				trialNetOutflow-trialCapacity,
				trialNetOutflow-account.NetDebitCap,
			)
			if trialDeficit >= largestDeficit {
				continue
			}

			removals = append(removals, TraceRemoval{
				PaymentID:     order.payment.PaymentID,
				DeficitBankID: bankWithLargestDeficit,
				DeficitBefore: largestDeficit,
				DeficitAfter:  trialDeficit,
				Reason:        "partial-removal-largest-deficit",
			})
			candidate = append(
				append([]settlementOrder(nil), candidate[:i]...),
				candidate[i+1:]...,
			)
			removed = true
			break
		}
		if !removed {
			break
		}
	}
	return candidate, removals
}

type bankPairGroup struct {
	Pair   [2]string
	Orders []settlementOrder
}

// reciprocalBankPairGroups returns only bank pairs with payments in both
// directions, ordered by the highest-priority order inside each pair.
func reciprocalBankPairGroups(orders []settlementOrder) []bankPairGroup {
	graph := buildPaymentGraph(orders)
	groups := []bankPairGroup{}
	for pair, pairOrders := range graph.pairs {
		hasFirstToSecond := false
		hasSecondToFirst := false
		for _, order := range pairOrders {
			if order.payment.PayerBankID == pair[0] {
				hasFirstToSecond = true
			} else {
				hasSecondToFirst = true
			}
		}
		if !hasFirstToSecond || !hasSecondToFirst {
			continue
		}
		sorted := append([]settlementOrder(nil), pairOrders...)
		sortOrders(sorted)
		groups = append(groups, bankPairGroup{Pair: pair, Orders: sorted})
	}

	sort.Slice(groups, func(i, j int) bool {
		comparison := compareOrderPriority(groups[i].Orders[0], groups[j].Orders[0])
		if comparison != 0 {
			return comparison < 0
		}
		if groups[i].Pair[0] != groups[j].Pair[0] {
			return groups[i].Pair[0] < groups[j].Pair[0]
		}
		return groups[i].Pair[1] < groups[j].Pair[1]
	})
	return groups
}

func ordersBetweenBanks(
	orders []settlementOrder,
	firstBankID string,
	secondBankID string,
) []settlementOrder {
	pair := [2]string{firstBankID, secondBankID}
	if pair[0] > pair[1] {
		pair[0], pair[1] = pair[1], pair[0]
	}
	return append([]settlementOrder(nil), buildPaymentGraph(orders).pairs[pair]...)
}

func removeOrders(
	orders []settlementOrder,
	removed []settlementOrder,
) []settlementOrder {
	removedIDs := map[string]bool{}
	for _, order := range removed {
		removedIDs[order.payment.PaymentID] = true
	}
	result := []settlementOrder{}
	for _, order := range orders {
		if !removedIDs[order.payment.PaymentID] {
			result = append(result, order)
		}
	}
	return result
}

func deadlineFallbackDue(order settlementOrder, cycleTime, safetyMargin int64) bool {
	return cycleTime+safetyMargin >= order.payment.Deadline
}
