package plugin

import (
	"context"
	"encoding/base64"

	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect/sql/schema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/DevilGenius/airgate-core/ent"
	enttask "github.com/DevilGenius/airgate-core/ent/task"

	"github.com/DevilGenius/airgate-core/internal/testdb"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

func TestContinuationRecoveryAdditionalEdges(t *testing.T) {
	t.Parallel()

	if recovered, err := recoverContinuationAffinityMissing(nil); recovered || err != nil {
		t.Fatalf("nil recover = %v/%v, want false nil", recovered, err)
	}
	if recovered, err := recoverContinuationAffinityMissing(&forwardState{continuationRecoveryApplied: true}); recovered || err != nil {
		t.Fatalf("already-applied recover = %v/%v, want false nil", recovered, err)
	}
	if recovered, err := recoverContinuationAffinityMissing(&forwardState{body: []byte(`{"model":`)}); recovered || err == nil {
		t.Fatalf("invalid JSON recover = %v/%v, want false error", recovered, err)
	}
	if recovered, err := recoverContinuationAffinityMissing(&forwardState{body: []byte(`{"model":"gpt-4.1"}`)}); recovered || err != nil {
		t.Fatalf("unchanged recover = %v/%v, want false nil", recovered, err)
	}

	state := &forwardState{
		body:               []byte(`{"model":"gpt-4.1","previous_response_id":"resp_old","reasoning_effort":"x-high"}`),
		previousResponseID: "resp_old",
	}
	recovered, err := recoverContinuationAffinityMissing(state)
	if err != nil || !recovered || state.reasoningEffort != "" {
		t.Fatalf("reasoning recover = recovered %v effort %q err %v", recovered, state.reasoningEffort, err)
	}
}

func TestDispatchChainBoundaryBranches(t *testing.T) {
	t.Parallel()

	var nilChain *dispatchChain
	if got := nilChain.Plans(); got != nil {
		t.Fatalf("nil Plans = %#v, want nil", got)
	}
	if got := nilChain.StartIndex(); got != 0 {
		t.Fatalf("nil StartIndex = %d, want 0", got)
	}
	if _, ok := nilChain.Advance(); ok {
		t.Fatal("nil Advance should fail")
	}
	if _, ok := nilChain.next(-5); ok {
		t.Fatal("nil next should fail")
	}
	if got := nilChain.candidateAt(0); got.SchedulingModel != "" {
		t.Fatalf("nil candidate = %+v", got)
	}

	chain := newDispatchChain([]sdk.DispatchPlan{{}, {SchedulingModel: " gpt-a "}})
	chain.floor = -1
	if got := chain.StartIndex(); got != 0 {
		t.Fatalf("negative floor StartIndex = %d, want 0", got)
	}
	chain.floor = 10
	if got := chain.StartIndex(); got != 2 {
		t.Fatalf("large floor StartIndex = %d, want len", got)
	}
	if _, ok := chain.Advance(); ok {
		t.Fatal("unselected Advance should fail")
	}
	blank := chain.Select(0)
	if blank.SchedulingModel != "" || chain.selected {
		t.Fatalf("blank Select = %+v selected=%v", blank, chain.selected)
	}
	chain.floor = 0
	if next, ok := chain.next(-5); !ok || next.Index != 1 {
		t.Fatalf("next from negative = %+v/%v, want index 1", next, ok)
	}
	chain.selected = true
	chain.current = -1
	chain.floor = 2
	if _, ok := chain.Advance(); ok {
		t.Fatal("Advance beyond candidates should fail")
	}
}

func TestTaskInputAssetAdditionalEdges(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	storage := newTestAssetStorage(t)
	largePayload := strings.Repeat("A", taskInputAssetThreshold)
	noComma := "data:image/png;base64" + largePayload
	if got, key, err := maybeStoreDataURI(ctx, storage, 1, noComma); err != nil || got != noComma || key != "" {
		t.Fatalf("no comma = %q/%q/%v", got[:20], key, err)
	}
	nonBase64 := "data:image/png;name=test," + largePayload
	if got, key, err := maybeStoreDataURI(ctx, storage, 1, nonBase64); err != nil || got != nonBase64 || key != "" {
		t.Fatalf("non-base64 = %q/%q/%v", got[:20], key, err)
	}

	rawData := []byte(strings.Repeat("r", taskInputAssetThreshold+1))
	rawRef := "data:image/png;base64," + base64.RawStdEncoding.EncodeToString(rawData)
	got, key, err := maybeStoreDataURI(ctx, storage, 7, rawRef)
	if err != nil || !strings.HasPrefix(got, "/assets-runtime/") || key == "" {
		t.Fatalf("raw base64 store = %q/%q/%v", got, key, err)
	}

	invalid := "data:image/png;base64," + strings.Repeat("@", taskInputAssetThreshold)
	if _, _, err := maybeStoreDataURI(ctx, storage, 1, invalid); err == nil {
		t.Fatal("invalid base64 should fail")
	}
	input := map[string]any{"bad": invalid}
	if _, err := normalizeTaskInputAssets(ctx, storage, 1, input); err == nil || !strings.Contains(err.Error(), "input[bad]") {
		t.Fatalf("map invalid error = %v", err)
	}
	nested := map[string]any{"items": []any{map[string]any{"bad": invalid}}}
	if _, err := normalizeTaskInputAssets(ctx, storage, 1, nested); err == nil || !strings.Contains(err.Error(), "input[bad]") {
		t.Fatalf("nested invalid error = %v", err)
	}
}

func TestTaskServiceValidationPayloadAndRouteEdges(t *testing.T) {
	t.Parallel()

	if _, err := validateTaskStatus("not-a-status"); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid status error = %v", err)
	}
	if err := validateTaskTransition(enttask.StatusPending, enttask.StatusPending); err != nil {
		t.Fatalf("same transition error = %v", err)
	}
	if err := validateTaskTransition(enttask.StatusCompleted, enttask.StatusPending); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("terminal transition error = %v", err)
	}
	if err := validateTaskTransition(enttask.StatusPending, enttask.StatusCompleted); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("invalid transition error = %v", err)
	}

	now := time.Now().UTC()
	usageID := 123
	publicID := "pub-1"
	idempotencyKey := "idem-1"
	payload := taskToPayload(&ent.Task{
		ID:                1,
		PluginID:          "plugin-a",
		TaskType:          "image",
		Status:            enttask.StatusCompleted,
		UserID:            2,
		Input:             map[string]interface{}{"prompt": "hi"},
		Output:            map[string]interface{}{"url": "x"},
		Attributes:        map[string]interface{}{"kind": "test"},
		Execution:         map[string]interface{}{"phase": "done"},
		UsageID:           &usageID,
		PublicTaskID:      &publicID,
		IdempotencyKey:    &idempotencyKey,
		CreatedAt:         now,
		UpdatedAt:         now,
		StartedAt:         &now,
		CompletedAt:       &now,
		CancelRequestedAt: &now,
		ExpiresAt:         &now,
	})
	for _, key := range []string{"input", "output", "attributes", "execution", "usage_id", "idempotency_key", "cancel_requested_at", "expires_at"} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("payload missing %s: %+v", key, payload)
		}
	}
}

func TestTaskServiceSQLiteAdditionalBranches(t *testing.T) {
	ctx := context.Background()
	db := testdb.OpenMemoryEnt(t, "plugin_task_service_edges", schema.WithGlobalUniqueID(false))
	t.Cleanup(func() { _ = db.Close() })
	t.Setenv("ASSETS_DIR", t.TempDir())
	host := &HostService{db: db}

	if _, err := host.createTask(ctx, "plugin-a", hostCreateTaskRequest{UserID: 1}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("create missing task type error = %v", err)
	}
	if _, err := host.createTask(ctx, "plugin-a", hostCreateTaskRequest{TaskType: "image"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("create missing user error = %v", err)
	}

	created, err := host.createTask(ctx, "plugin-a", hostCreateTaskRequest{
		PluginID:       "plugin-b",
		UserID:         7,
		TaskType:       "image",
		Input:          map[string]interface{}{"prompt": "first"},
		Execution:      map[string]interface{}{"phase": "queued"},
		IdempotencyKey: "idem",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	taskPayload := created["task"].(map[string]interface{})
	taskID := int(taskPayload["id"].(int64))
	if taskPayload["plugin_id"] != "plugin-b" || taskPayload["max_attempts"] != 3 {
		t.Fatalf("created payload = %+v", taskPayload)
	}
	again, err := host.createTask(ctx, "plugin-b", hostCreateTaskRequest{
		UserID:         7,
		TaskType:       "image",
		Input:          map[string]interface{}{"prompt": "second"},
		IdempotencyKey: "idem",
	})
	if err != nil {
		t.Fatalf("idempotent create: %v", err)
	}
	if again["task"].(map[string]interface{})["id"] != taskPayload["id"] {
		t.Fatalf("idempotent create returned different task: %+v", again)
	}

	if _, err := host.updateTask(ctx, "plugin-b", hostUpdateTaskRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("update missing id error = %v", err)
	}
	if _, err := host.updateTask(ctx, "plugin-b", hostUpdateTaskRequest{TaskID: int64(taskID + 1000)}); status.Code(err) != codes.NotFound {
		t.Fatalf("update not found error = %v", err)
	}
	if _, err := host.updateTask(ctx, "plugin-b", hostUpdateTaskRequest{TaskID: int64(taskID), Status: "not-a-status"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("update invalid status error = %v", err)
	}
	if _, err := host.updateTask(ctx, "plugin-b", hostUpdateTaskRequest{TaskID: int64(taskID), Status: enttask.StatusCompleted.String()}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("update invalid transition error = %v", err)
	}

	progress := 42
	stage := "running"
	usageID := 99
	updated, err := host.updateTask(ctx, "plugin-b", hostUpdateTaskRequest{
		TaskID:       int64(taskID),
		Status:       enttask.StatusProcessing.String(),
		Progress:     &progress,
		Stage:        &stage,
		Output:       map[string]interface{}{"partial": true},
		Attributes:   map[string]interface{}{"kind": "edge"},
		Execution:    map[string]interface{}{"phase": "run"},
		ErrorType:    "temporary",
		ErrorCode:    "warming_up",
		ErrorMessage: "warmup",
		UsageID:      &usageID,
	})
	if err != nil {
		t.Fatalf("update processing task: %v", err)
	}
	updatedTask := updated["task"].(map[string]interface{})
	if updatedTask["stage"] != stage || updatedTask["progress"] != progress || updatedTask["started_at"] == nil || updatedTask["usage_id"] != usageID {
		t.Fatalf("updated processing task = %+v", updatedTask)
	}
	if _, err := host.updateTask(ctx, "plugin-b", hostUpdateTaskRequest{TaskID: int64(taskID), Status: enttask.StatusCompleted.String()}); err != nil {
		t.Fatalf("complete task: %v", err)
	}
	completed, err := db.Task.Get(ctx, taskID)
	if err != nil {
		t.Fatalf("get completed task: %v", err)
	}
	if completed.CompletedAt == nil {
		t.Fatal("completed task should set completed_at")
	}

	if _, err := host.getTask(ctx, "plugin-b", hostGetTaskRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("get missing id error = %v", err)
	}
	if _, err := host.getTask(ctx, "plugin-b", hostGetTaskRequest{TaskID: int64(taskID + 2000)}); status.Code(err) != codes.NotFound {
		t.Fatalf("get not found error = %v", err)
	}
	if _, err := host.listTasks(ctx, "plugin-b", hostListTasksRequest{Status: "not-a-status"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("list invalid status error = %v", err)
	}
	listed, err := host.listTasks(ctx, "plugin-b", hostListTasksRequest{UserID: 7, TaskType: "image", Status: enttask.StatusCompleted.String(), Limit: 200})
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	if listed["total"].(int) != 1 {
		t.Fatalf("listed total = %+v", listed)
	}

	running, err := host.createTask(ctx, "plugin-b", hostCreateTaskRequest{UserID: 7, TaskType: "video"})
	if err != nil {
		t.Fatalf("create running task: %v", err)
	}
	runningID := int(running["task"].(map[string]interface{})["id"].(int64))
	if _, err := host.deleteTask(ctx, "plugin-b", hostDeleteTaskRequest{TaskID: int64(runningID)}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("delete running task error = %v", err)
	}
	if _, err := host.deleteTask(ctx, "plugin-b", hostDeleteTaskRequest{PluginID: "plugin-b", TaskID: int64(taskID + 3000)}); status.Code(err) != codes.NotFound {
		t.Fatalf("delete not found error = %v", err)
	}
	if _, err := host.deleteTask(ctx, "plugin-a", hostDeleteTaskRequest{PluginID: "plugin-b", TaskID: int64(taskID), UserID: 7}); err != nil {
		t.Fatalf("delete completed task with plugin override: %v", err)
	}
}
