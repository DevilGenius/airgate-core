package plugin

import (
	"net/http"
	"os"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/DevilGenius/airgate-sdk/execution"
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

func TestClientInvalidRequest_ContextTooLarge(t *testing.T) {
	t.Parallel()

	result := (execution.Result{
		Status: execution.Failed,
		Failure: &execution.Failure{
			Class:      execution.InvalidRequest,
			HTTPStatus: http.StatusRequestEntityTooLarge,
			Message:    "upstream request entity too large",
		},
	}).WithUpstreamError([]byte(`{"error":{"message":"HTTP 413 request entity too large","type":"invalid_request_error","code":"context_too_large"}}`))

	if got := ClientInvalidRequest(result); got != contextTooLargeMessage {
		t.Fatalf("message = %q, want %q", got, contextTooLargeMessage)
	}
}

func TestClientInvalidRequest_DefaultWhenNoMessage(t *testing.T) {
	t.Parallel()

	result := execution.Result{
		Status: execution.Failed,
		Failure: &execution.Failure{
			Class:      execution.InvalidRequest,
			HTTPStatus: http.StatusBadRequest,
		},
	}

	if got := ClientInvalidRequest(result); got != defaultClientErrorMessage {
		t.Fatalf("message = %q, want %q", got, defaultClientErrorMessage)
	}
}
