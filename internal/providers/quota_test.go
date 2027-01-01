package providers

import (
	"net/http"
	"testing"

	"github.com/amu/gax/sdk/model"
)

func TestPaymentRequiredAndInsufficientBalanceMapToQuota(t *testing.T) {
	body := []byte(`{"type":"error","error":{"type":"insufficient_balance_error","message":"insufficient balance (1008)","http_code":"402"}}`)
	err := openAIErrorFromBody(http.StatusPaymentRequired, http.Header{}, body, false, model.Usage{})
	if err.Category != model.ErrorQuota || err.Replayable || err.Attempts != 1 {
		t.Fatalf("402 classification = %+v", err)
	}
	err = httpStatusError(http.StatusBadRequest, http.Header{}, []byte("insufficient balance"), false, nil)
	if err.Category != model.ErrorQuota || err.Replayable {
		t.Fatalf("balance text classification = %+v", err)
	}
}
