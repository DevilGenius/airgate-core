package plugin

import (
	"net/http"

	"os"

	"testing"

	"github.com/gin-gonic/gin"

	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

// TestMain 在所有并行测试启动前调一次 gin.SetMode，避免 SetMode 内部变量
// 被多个 t.Parallel() goroutine 同时写导致 -race 告警。
func TestMain(m *testing.M) {
	if runGenerationFixture() {
		return
	}
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

func TestSanitizedClientErrorMessage_ContextTooLarge(t *testing.T) {
	t.Parallel()

	outcome := sdk.ForwardOutcome{
		Kind: sdk.OutcomeClientError,
		Upstream: sdk.UpstreamResponse{
			StatusCode: http.StatusRequestEntityTooLarge,
			Body:       []byte(`{"error":{"message":"HTTP 413 request entity too large","type":"invalid_request_error","code":"context_too_large"}}`),
		},
		Reason: "upstream request entity too large",
	}

	if got := sanitizedClientErrorMessage(outcome); got != contextTooLargeMessage {
		t.Fatalf("message = %q, want %q", got, contextTooLargeMessage)
	}
}

func TestSanitizedClientErrorMessage_DefaultWhenNoMessage(t *testing.T) {
	t.Parallel()

	outcome := sdk.ForwardOutcome{
		Kind:     sdk.OutcomeClientError,
		Upstream: sdk.UpstreamResponse{StatusCode: http.StatusBadRequest},
	}

	if got := sanitizedClientErrorMessage(outcome); got != defaultClientErrorMessage {
		t.Fatalf("message = %q, want %q", got, defaultClientErrorMessage)
	}
}
