package plugin

import (
	"os/exec"
	"testing"

	"github.com/DevilGenius/airgate-core/ent"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

func TestMatchPluginByPlatformAndPath(t *testing.T) {
	mgr := &Manager{
		instances: map[string]*PluginInstance{
			"openai-plugin":    {Name: "openai-plugin", Platform: "openai"},
			"anthropic-plugin": {Name: "anthropic-plugin", Platform: "anthropic"},
		},
		routeCache: map[string][]sdk.RouteDefinition{
			"openai-plugin": {
				{Method: "POST", Path: "/v1/messages"},
			},
			"anthropic-plugin": {
				{Method: "POST", Path: "/v1/messages"},
			},
		},
	}

	openai := &ent.Account{ID: 1, Platform: "openai"}
	anthropic := &ent.Account{ID: 2, Platform: "anthropic"}
	restore := routegraph.SetSnapshotForTesting([]*ent.Group{
		{ID: 1, Edges: ent.GroupEdges{Accounts: []*ent.Account{openai}}},
		{ID: 2, Edges: ent.GroupEdges{Accounts: []*ent.Account{openai, anthropic}}},
	})
	defer restore()
	if got, ambiguous := mgr.matchPluginByPathPrefix("/v1/messages", routegraph.Group(1)); ambiguous || got == nil || got.Platform != "openai" {
		t.Fatalf("unexpected single eligible plugin: %v", got)
	}
	if got, ambiguous := mgr.matchPluginByPathPrefix("/v1/messages", routegraph.Group(2)); !ambiguous || got != nil {
		t.Fatal("shared direct route must require a platform rather than pick a random plugin")
	}

	inst := mgr.MatchPluginByPlatformAndPath("anthropic", "/v1/messages")
	if inst == nil {
		t.Fatal("expected plugin instance, got nil")
	} else if inst.Platform != "anthropic" {
		t.Fatalf("expected anthropic plugin, got %q", inst.Platform)
	}
}

func TestMatchPluginByPlatformAndPathRejectsUnsupportedPath(t *testing.T) {
	mgr := &Manager{
		instances: map[string]*PluginInstance{
			"openai-plugin": {Name: "openai-plugin", Platform: "openai"},
		},
		routeCache: map[string][]sdk.RouteDefinition{
			"openai-plugin": {
				{Method: "POST", Path: "/v1/chat/completions"},
			},
		},
	}

	inst := mgr.MatchPluginByPlatformAndPath("openai", "/v1/messages")
	if inst != nil {
		t.Fatalf("expected no plugin match, got %q", inst.Name)
	}
}

func TestMatchRoutePathRequiresSegmentBoundary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		routePath string
		path      string
		want      bool
	}{
		{name: "exact", routePath: "/v1", path: "/v1", want: true},
		{name: "segment child", routePath: "/v1", path: "/v1/chat/completions", want: true},
		{name: "trailing slash route", routePath: "/v1/", path: "/v1/chat/completions", want: true},
		{name: "version sibling", routePath: "/v1", path: "/v10/models", want: false},
		{name: "name sibling", routePath: "/v1/foo", path: "/v1/foobar", want: false},
		{name: "empty route", routePath: "", path: "/v1", want: false},
		{name: "missing prefix", routePath: "/v1/messages", path: "/v1/chat/completions", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := matchRoutePath(tt.routePath, tt.path); got != tt.want {
				t.Fatalf("matchRoutePath(%q, %q) = %v, want %v", tt.routePath, tt.path, got, tt.want)
			}
		})
	}
}

func TestParseGithubRepo(t *testing.T) {
	owner, name, err := parseGithubRepo("https://github.com/acme/airgate-plugin.git")
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if owner != "acme" || name != "airgate-plugin" {
		t.Fatalf("expected acme/airgate-plugin, got %s/%s", owner, name)
	}
}

func TestGithubReleaseAPIURLs(t *testing.T) {
	tests := []struct {
		name    string
		version string
		want    []string
	}{
		{
			name:    "latest",
			version: "",
			want: []string{
				"https://api.github.com/repos/acme/airgate-plugin/releases/latest",
			},
		},
		{
			name:    "plain version tries v-prefixed fallback",
			version: "1.2.3",
			want: []string{
				"https://api.github.com/repos/acme/airgate-plugin/releases/tags/1.2.3",
				"https://api.github.com/repos/acme/airgate-plugin/releases/tags/v1.2.3",
			},
		},
		{
			name:    "v-prefixed version tries plain fallback",
			version: "v1.2.3",
			want: []string{
				"https://api.github.com/repos/acme/airgate-plugin/releases/tags/v1.2.3",
				"https://api.github.com/repos/acme/airgate-plugin/releases/tags/1.2.3",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := githubReleaseAPIURLs("acme", "airgate-plugin", tt.version)
			if len(got) != len(tt.want) {
				t.Fatalf("len(got) = %d, want %d: %#v", len(got), len(tt.want), got)
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Fatalf("got[%d] = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestNoStaticModelsWithoutRoutingRuntime(t *testing.T) {
	if got := (&Manager{}).GetModels("openai"); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestNewPluginClientConfigSetsStartTimeout(t *testing.T) {
	mgr := &Manager{}
	cfg := mgr.newPluginClientConfig(exec.Command("sh", "-c", "exit 0"), false, nil)

	if cfg.StartTimeout != pluginStartTimeout {
		t.Fatalf("StartTimeout = %v, want %v", cfg.StartTimeout, pluginStartTimeout)
	}
}
