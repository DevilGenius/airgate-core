package account

import (
	"context"
	"errors"
	"testing"
)

func TestGetSingleAccountUsageSkipsAPIKeyProbe(t *testing.T) {
	service := NewService(stubRepository{
		findByID: func(_ context.Context, id int, opts LoadOptions) (Account, error) {
			if id != 42 {
				t.Fatalf("FindByID id = %d, want 42", id)
			}
			if opts.WithGroups || !opts.WithProxy {
				t.Fatalf("FindByID opts = %+v, want proxy only", opts)
			}
			return Account{ID: id, Platform: "custom", Type: "apikey", State: "active"}, nil
		},
	}, nil, nil, nil)

	if _, err := service.GetSingleAccountUsage(t.Context(), 42, true); !errors.Is(err, ErrUsageRefreshUnsupported) {
		t.Fatalf("unexpected manual API key probe result: %v", err)
	}
	got, err := service.GetSingleAccountUsage(t.Context(), 42, false)
	if err != nil {
		t.Fatalf("GetSingleAccountUsage() error = %v", err)
	}
	if _, ok := got["today_stats"]; !ok || len(got) != 1 {
		t.Fatalf("GetSingleAccountUsage() = %#v, want only zero today_stats", got)
	}
}

func TestManualUsageRefreshDoesNotReportBusyOrUnavailableAsSuccess(t *testing.T) {
	service := NewService(stubRepository{
		findByID: func(context.Context, int, LoadOptions) (Account, error) {
			return Account{ID: 7, Platform: "custom", Type: "oauth"}, nil
		},
	}, nil, nil, nil)
	if got, err := service.GetSingleAccountUsage(t.Context(), 7, true); !errors.Is(err, ErrUsageRefresh) || got != nil {
		t.Fatalf("unavailable plugin returned data=%v err=%v", got, err)
	}
	if len(service.usage.reserveUsageProbes([]int{7}, true)) != 1 {
		t.Fatal("failed to reserve background probe")
	}
	defer service.usage.finishUsageProbe(7, false)
	if got, err := service.GetSingleAccountUsage(t.Context(), 7, true); !errors.Is(err, ErrUsageRefreshing) || got != nil {
		t.Fatalf("busy probe returned data=%v err=%v", got, err)
	}
}
