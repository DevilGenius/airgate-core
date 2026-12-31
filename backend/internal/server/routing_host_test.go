package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"net/http"
	"testing"

	"github.com/go-redis/redismock/v9"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/ent/account"
	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/plugin"
	rm "github.com/DevilGenius/airgate-core/internal/requestmonitoring"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

func hostRouteFixture(t *testing.T) (plugin.HostGeneration, []routingbundle.HostRoute) {
	t.Helper()
	catalog, err := routingbundle.DecodeCatalog([]byte(`{"bundle_id":1,"models":[{"key":"demo","enabled":true,"pricing":{"currency":"USD","meter_scheme":"openai.api.tokens","meter_scheme_version":1,"rates":[{"dimension":"input","amount":"1","per":"1"},{"dimension":"output","amount":"1","per":"1"},{"dimension":"cache_read","amount":"1","per":"1"},{"dimension":"cache_write","amount":"1","per":"1"}]}}],"requests":[{"key":"demo","layers":[{"max_attempts":1,"routes":[{"pool":"default","model":"demo","platform":"openai","execution_template":"api_key","protocol":"responses"}]}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	meter := generation.TokenMeter("responses")
	ep := execution.Endpoint{Interface: protocol.Interface{Protocol: "responses", Operation: "generate", Transport: "http"}, HTTPPaths: []string{"/v1/responses"}, MeterScheme: meter.ID, MeterVersion: 1}
	discovery, err := routingbundle.NewDiscovery(map[string]execution.Description{"openai": {Templates: []execution.Template{{ID: "api_key", AccountType: "apikey", Interfaces: []execution.Endpoint{ep}}}, MeterSchemes: []metering.Scheme{meter}}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := routingbundle.Compile(catalog, discovery)
	if err != nil {
		t.Fatal(err)
	}
	groups := []*ent.Group{{ID: 18}, {ID: 19}, {ID: 20}, {ID: 21, IsExclusive: true}}
	for _, g := range groups {
		g.Edges.Accounts = []*ent.Account{{ID: g.ID, Type: "apikey", Platform: "openai", State: account.StateActive}}
	}
	groups[2].Edges.Accounts[0].State = account.StateDisabled
	t.Cleanup(routegraph.SetSnapshotForTesting(groups))
	req := plugin.HostGeneration{UserID: 4, Plugin: "chat", Model: "demo", Path: "/v1/responses", Operation: "generate", Body: []byte(`{"model":"demo","input":"hello"}`)}
	var routes []routingbundle.HostRoute
	for _, g := range groups {
		routes = append(routes, routingbundle.HostRoute{GroupID: int64(g.ID), Snapshot: snapshot})
	}
	return req, routes
}

func TestAutomaticHostFiltersTailAndPinsContinuation(t *testing.T) {
	req, routes := hostRouteFixture(t)
	rdb, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = rdb.Close() })
	s := scheduler.NewScheduler(nil, rdb)
	run := &hostRun{}
	got, code, msg := run.prepare(t.Context(), s, req, append([]routingbundle.HostRoute{routes[0]}, routes[2:]...), true)
	if code != 0 || len(got) != 1 || got[0].GroupID != 18 {
		t.Fatal(got, code, msg)
	}
	hash := func(v string) string { x := sha256.Sum256([]byte(v)); return hex.EncodeToString(x[:]) }
	prefix := "ag:routing:affinity:" + hash(hostSessionScope(4, 0, "chat")) + ":"
	for _, tc := range []struct {
		body, key string
		group     int64
		want      int
	}{
		{`{"model":"demo","previous_response_id":"b","input":"next"}`, "state:responses:" + hash("b"), 19, 0},
		{`{"model":"demo","prompt_cache_key":"s","input":[{"type":"function_call_output","call_id":"1"}]}`, "session:" + hash("pcache:s"), 19, 0},
		{`{"model":"demo","previous_response_id":"b"}`, "state:responses:" + hash("b"), 21, 503},
		{`{"model":"demo","previous_response_id":"b"}`, "state:responses:" + hash("b"), 99, 400},
	} {
		req.Body = []byte(tc.body)
		run = &hostRun{}
		raw, _ := json.Marshal(scheduler.RouteTarget{AccountID: 19, HostGroup: tc.group, Anchor: hash("b"), Endpoint: "target"})
		mock.ExpectGet(prefix + tc.key).SetVal(string(raw))
		got, code, msg = run.prepare(t.Context(), s, req, routes, false)
		if code != tc.want || code == 0 && (len(got) != 1 || got[0].GroupID != 19 || !run.affinity.Required()) {
			t.Fatal(tc, got, code, msg)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAutomaticHostPreDispatchPolicyAndDiagnostics(t *testing.T) {
	req, routes := hostRouteFixture(t)
	req.Body = []byte(`{"model":"demo","input":"hello","tools":[{"type":"web_search"}]}`)
	run := &hostRun{}
	_, code, msg := run.prepare(t.Context(), nil, req, routes, true)
	if code != 0 {
		t.Fatal(code, msg)
	}
	iface, _ := routes[0].Snapshot.NativeHTTP(req.Path)
	call := nativeCall{host: run, info: &auth.APIKeyInfo{GroupOperationPolicies: map[string]bool{"tools.deny.web_search": true}}, snapshot: routes[0].Snapshot, iface: iface, path: req.Path, writer: &hostWriter{header: make(http.Header)}}
	for _, more := range []bool{true, false} {
		run.chain.More = more
		run.chain.Next = false
		o := &nativeObservation{}
		o.event.Report.Errors = []rm.AttemptError{{Attempt: 1}}
		code, msg = (&Server{}).executeNative(t.Context(), o, call, req.Body)
		if code != 403 || run.chain.Next != more || o.event.Message != msg || msg == "" {
			t.Fatal(code, msg, run.chain.Next, o.event.Message)
		}
	}
	run.chain.More = true
	call.info.GroupOperationPolicies = nil
	if code, _ := (&Server{}).executeNative(t.Context(), &nativeObservation{}, call, req.Body); code != 402 || run.chain.Next {
		t.Fatal("balance rejection must stay terminal", code)
	}
}
