package orders

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"

	caravanrpc "github.com/paulxiep/caravan/rpc/go"
)

const limitCents int64 = 10_000

// BillingService implements BillingProvider with in-memory receipt tracking.
type BillingService struct {
	mu       sync.Mutex
	issued   int
	receipts map[string]struct{}
}

// NewBilling returns a fresh BillingService.
func NewBilling() *BillingService {
	return &BillingService{
		receipts: make(map[string]struct{}),
	}
}

func (b *BillingService) Charge(ctx context.Context, in ChargeInput) (Receipt, error) {
	logBilling(ctx, "charge")

	b.mu.Lock()
	defer b.mu.Unlock()

	if in.AmountCents > limitCents {
		return Receipt{}, &CardDeclined{
			Message: "the card was declined",
			Details: Decline{
				Reason: fmt.Sprintf("%s may spend %d cents", in.CustomerId, limitCents),
			},
		}
	}

	b.issued++
	id := fmt.Sprintf("%s-%d", in.Currency, b.issued)
	if b.receipts == nil {
		b.receipts = make(map[string]struct{})
	}
	b.receipts[id] = struct{}{}

	var doc *[]byte
	if len(in.Signature) > 0 {
		cloned := bytes.Clone(in.Signature)
		doc = &cloned
	}

	return Receipt{
		Id:          id,
		AmountCents: in.AmountCents,
		Document:    doc,
	}, nil
}

func (b *BillingService) Refund(ctx context.Context, in RefundInput) error {
	logBilling(ctx, "refund")

	b.mu.Lock()
	defer b.mu.Unlock()

	if _, ok := b.receipts[in.ReceiptId]; ok {
		delete(b.receipts, in.ReceiptId)
		return nil
	}
	return &NotFound{Message: "no such receipt"}
}

func logBilling(ctx context.Context, method string) {
	traceID := ""
	if tc, ok := caravanrpc.TraceContextFrom(ctx); ok {
		parts := strings.Split(tc.Traceparent, "-")
		if len(parts) > 1 {
			traceID = parts[1]
		}
	}
	fmt.Printf("billing: %s trace=%s\n", method, traceID)
}
