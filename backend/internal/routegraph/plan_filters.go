package routegraph

import (
	"slices"
	"sync"
	"time"

	"github.com/DevilGenius/airgate-core/internal/plantype"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

var platformPlanFilters sync.Map // platform -> immutable []plantype.Filter
var defaultPlanFilters = plantype.ResolveFilters(nil)

func accountPlanFilters(platform string) []plantype.Filter {
	if filters, ok := platformPlanFilters.Load(platform); ok {
		return filters.([]plantype.Filter)
	}
	return defaultPlanFilters
}

// SetPlatformAccountPlans runs at plugin publication/removal, not per request.
// Reclassify cached account nodes so hot updates take effect immediately.
func SetPlatformAccountPlans(platform string, plans []sdk.AccountPlan) {
	if platform == "" {
		return
	}
	filters := plantype.ResolveFilters(plans)
	updateMu.Lock()
	defer updateMu.Unlock()
	platformPlanFilters.Store(platform, filters)
	base := Current()
	if base == nil {
		return
	}
	next := cloneSnapshot(base)
	for _, group := range base.groupsByID {
		var accounts []*AccountNode
		for i, account := range group.Accounts {
			if account == nil || account.Account == nil || account.Account.Platform != platform {
				continue
			}
			if accounts == nil {
				accounts = slices.Clone(group.Accounts)
			}
			accounts[i] = buildAccountNode(account.Account)
		}
		if accounts != nil {
			putGroupNode(next, withAccountNodes(group, accounts))
		}
	}
	next.refreshedAt = time.Now()
	snapshotValue.Store(next)
}
