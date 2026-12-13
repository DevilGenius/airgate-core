package plugin

import (
	"testing"
)

func TestNormalizeRequestedReasoningEffort(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{" MAX ", "max"}, {"\tULTRA\n", "ultra"}, {"maximum", "max"},
		{"x-high", "xhigh"}, {"extra_high", "xhigh"}, {"very high", "xhigh"},
		{"min", "minimal"}, {"off", "none"}, {"disabled", "none"},
		{"low", "low"}, {"medium", "medium"}, {"high", "high"},
		{"unexpected-value", ""}, {"max<script>", ""}, {"", ""}, {"   ", ""},
	} {
		if got := normalizeRequestedReasoningEffort(tc.input); got != tc.want {
			t.Errorf("normalizeRequestedReasoningEffort(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}
