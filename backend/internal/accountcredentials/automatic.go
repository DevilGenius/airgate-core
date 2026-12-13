// Package accountcredentials owns automatic credential persistence.
package accountcredentials

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"maps"

	"entgo.io/ent/dialect/sql"

	"github.com/DevilGenius/airgate-core/ent"
	entaccount "github.com/DevilGenius/airgate-core/ent/account"
	"github.com/DevilGenius/airgate-core/internal/accountidentity"
	"github.com/DevilGenius/airgate-core/internal/accountscope"
)

// UpdateAutomatic merges a provider patch against the latest stored account.
// A concurrent edit forces a fresh read before the patch is applied again.
func UpdateAutomatic(ctx context.Context, db *ent.Client, id int, patch map[string]string) (*ent.Account, error) {
	for attempt := 0; attempt < 5; attempt++ {
		current, err := accountscope.QueryByID(db, id).Only(ctx)
		if err != nil {
			return nil, accountscope.NormalizeNotFoundError(err)
		}
		email, credentials, err := accountidentity.Resolve(current.Email, current.Credentials)
		if err != nil {
			return nil, err
		}
		if credentials == nil {
			credentials = map[string]string{}
		}
		for key, value := range patch {
			if key == "email" {
				normalized, normalizeErr := accountidentity.NormalizeOptional(&value)
				if normalizeErr != nil {
					slog.Warn("invalid_automatic_account_email", "account_id", id, "error", normalizeErr)
				} else {
					email = normalized
				}
				continue
			}
			credentials[key] = value
		}
		credentials = accountidentity.SyncCredentials(credentials, email)
		emailEqual := (email == nil && current.Email == nil) || (email != nil && current.Email != nil && *email == *current.Email)
		if emailEqual && maps.Equal(credentials, current.Credentials) {
			return current, nil
		}
		previous, err := json.Marshal(current.Credentials, json.Deterministic(true))
		if err != nil {
			return nil, err
		}
		builder := accountscope.UpdateOneID(db, id).
			Where(func(selector *sql.Selector) {
				selector.Where(sql.EQ(entaccount.FieldCredentials, jsontext.Value(previous)))
			}).SetCredentials(credentials)
		if current.Email == nil {
			builder.Where(entaccount.EmailIsNil())
		} else {
			builder.Where(entaccount.EmailEQ(*current.Email))
		}
		if email == nil {
			builder.ClearEmail()
		} else {
			builder.SetEmail(*email)
		}
		updated, err := builder.Save(ctx)
		if ent.IsNotFound(err) {
			continue
		}
		return updated, err
	}
	return nil, fmt.Errorf("account %d changed repeatedly during credential refresh", id)
}
