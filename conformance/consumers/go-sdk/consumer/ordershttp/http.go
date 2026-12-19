package ordershttp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	caravanrpc "github.com/paulxiep/caravan/rpc/go"
)

const maxSafeInt int64 = (1 << 53) - 1

// ReceiptResponse holds the fields returned by Billing.Charge.
type ReceiptResponse struct {
	ID          string
	AmountCents int64
	Document    *[]byte
	Note        *string
}

// DeclinedError represents a CardDeclined error from Billing.Charge.
type DeclinedError struct {
	Message string
	Reason  string
}

func (e *DeclinedError) Error() string {
	return e.Message
}

// NotFoundError represents a NotFound error from Billing.Refund.
type NotFoundError struct {
	Message string
}

func (e *NotFoundError) Error() string {
	return e.Message
}

// Callers decouples the Orders HTTP server from any specific Billing package.
type Callers struct {
	Charge func(ctx context.Context, customerID string, amountCents int64, currency *string, signature []byte) (ReceiptResponse, error)
	Refund func(ctx context.Context, receiptID string) error
}

// ServeOrders runs the Orders HTTP server on PORT (default 8080) until ctx is
// cancelled or the listener fails.
func ServeOrders(ctx context.Context, callers Callers) error {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	ln, err := net.Listen("tcp", ":"+port)
	if err != nil {
		return err
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCtx := caravanrpc.WithTraceContext(r.Context(), caravanrpc.TraceContext{
			Traceparent: r.Header.Get("Traceparent"),
			Tracestate:  r.Header.Get("Tracestate"),
		})

		q := r.URL.Query()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/charges":
			amountCents, err := strconv.ParseInt(q.Get("amount"), 10, 64)
			if err != nil || amountCents < -maxSafeInt || amountCents > maxSafeInt {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"error": "amount is a number of cents",
				})
				return
			}
			customerID := q.Get("customer")
			var currency *string
			if q.Has("currency") {
				v := q.Get("currency")
				currency = &v
			}
			signature, err := io.ReadAll(r.Body)
			if err != nil {
				writeError(w, err)
				return
			}
			receipt, err := callers.Charge(reqCtx, customerID, amountCents, currency, signature)
			if err != nil {
				writeError(w, err)
				return
			}
			type chargeJSON struct {
				ID          string  `json:"id"`
				AmountCents int64   `json:"amountCents"`
				Document    *string `json:"document,omitempty"`
				Note        *string `json:"note,omitempty"`
			}
			resp := chargeJSON{
				ID:          receipt.ID,
				AmountCents: receipt.AmountCents,
				Note:        receipt.Note,
			}
			if receipt.Document != nil {
				encoded := base64.StdEncoding.EncodeToString(*receipt.Document)
				resp.Document = &encoded
			}
			writeJSON(w, http.StatusOK, resp)

		case r.Method == http.MethodPost && r.URL.Path == "/refunds":
			receiptID := q.Get("receipt")
			if err := callers.Refund(reqCtx, receiptID); err != nil {
				writeError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"refunded": receiptID,
			})

		default:
			writeJSON(w, http.StatusNotFound, map[string]any{
				"error": "no such route",
			})
		}
	})

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 30 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		<-errCh
		return nil
	case err := <-errCh:
		return err
	}
}

func writeError(w http.ResponseWriter, err error) {
	var declined *DeclinedError
	if errors.As(err, &declined) {
		writeJSON(w, http.StatusPaymentRequired, map[string]any{
			"error":   "CardDeclined",
			"message": declined.Message,
			"details": map[string]any{
				"reason": declined.Reason,
			},
		})
		return
	}
	var notFound *NotFoundError
	if errors.As(err, &notFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "NotFound",
			"message": notFound.Message,
		})
		return
	}
	fmt.Fprintln(os.Stderr, err)
	var transport *caravanrpc.TransportError
	if errors.As(err, &transport) {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": "Billing is unavailable",
		})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{
		"error": "internal error",
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		raw = []byte(`{"error":"internal error"}`)
		status = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// BillingHTTPClient records each outbound attempt, including failed connections.
func BillingHTTPClient() *http.Client {
	return &http.Client{Transport: billingTransport{base: http.DefaultTransport}}
}

type billingTransport struct {
	base http.RoundTripper
}

func (t billingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	_, rest, _ := strings.Cut(req.Header.Get("Traceparent"), "-")
	traceID, _, _ := strings.Cut(rest, "-")
	fmt.Printf("orders-rpc: %s trace=%s\n", req.Method, traceID)
	return t.base.RoundTrip(req)
}
