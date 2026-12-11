package registry_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/audit"
	"github.com/cyljacky02/fumeki/internal/registry"
	"github.com/cyljacky02/fumeki/internal/store"
)

func TestRegistryImportKeepsStableIDsAndHistoricalOwnerMapping(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "db"), audit.Schema, registry.Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	actor := access.Operator()
	importRevision := func(payload string) registry.Revision {
		t.Helper()
		revision, err := registry.Import(ctx, db, actor, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		return revision
	}
	first := importRevision(`{"systems":[{"name":"BILLING","aliases":["Invoices"],"primary_owner":{"name":"Alex"}}]}`)
	second := importRevision(`{"systems":[{"name":" billing ","primary_owner":{"name":"Alex"},"alternate_owners":[{"name":"Robin"}]}]}`)
	if first.ID == second.ID || first.Systems[0].ID != second.Systems[0].ID || first.Systems[0].PrimaryOwner.ID != second.Systems[0].PrimaryOwner.ID {
		t.Fatalf("unstable systems or owners: %+v then %+v", first, second)
	}
	third := importRevision(fmt.Sprintf(`{"systems":[{"id":%q,"name":"Payment System","primary_owner":{"id":%q,"name":"Alexander"}}]}`,
		first.Systems[0].ID, first.Systems[0].PrimaryOwner.ID))
	if third.Systems[0].ID != first.Systems[0].ID || third.Systems[0].PrimaryOwner.ID != first.Systems[0].PrimaryOwner.ID {
		t.Fatalf("explicit rename changed identifiers: %+v", third)
	}
	old, err := registry.Get(ctx, db, actor, first.ID)
	if err != nil || old.Systems[0].Name != "BILLING" || old.Systems[0].PrimaryOwner.Name != "Alex" || len(old.Systems[0].AlternateOwners) != 0 {
		t.Fatalf("historical revision changed: %+v, %v", old, err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		latest, err := registry.LatestTx(ctx, tx, actor)
		if err != nil || latest.ID != third.ID {
			t.Fatalf("transactional latest = %+v, %v", latest, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Import(ctx, db, actor, strings.NewReader(`{"systems":[{"name":"billing"}]}`)); !errors.Is(err, registry.ErrInvalidImport) {
		t.Fatalf("missing owner import returned %v", err)
	}
}
