// Package purge is the part calendar plays in the delete of an account: identity lists the deleted users, calendar
// clears their name from the days they wrote and marks them purged.
package purge

import (
	"context"

	"github.com/huponx/gocommon/identityclient"
)

// Service is the name calendar marks deleted users with in identity.
const Service = "calendar"

const batch = 500

// Forgetter clears the user of the rows of the service; *store.Store implements it.
type Forgetter interface {
	ForgetUser(ctx context.Context, userID string, batch int) (int64, error)
}

// Run clears and marks every deleted user identity lists for the service. Safe to run again and from many replicas
// (the update is idempotent).
func Run(ctx context.Context, p identityclient.Purger, st Forgetter) error {
	after := ""
	for {
		users, err := p.ListDeleted(ctx, Service, after, batch)
		if err != nil {
			return err
		}
		if len(users) == 0 {
			return nil
		}
		for _, u := range users {
			after = u.ID
			for {
				n, err := st.ForgetUser(ctx, u.ID, batch)
				if err != nil {
					return err
				}
				if n < batch {
					break
				}
			}
			if err := p.MarkPurged(ctx, Service, u.ID, true); err != nil {
				return err
			}
		}
	}
}
