package registry

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/cyljacky02/fumeki/internal/access"
	"github.com/cyljacky02/fumeki/internal/store"
)

// Schema stores complete immutable Registry revisions so historical lookups
// can never see a later import's names, assignments, or ordering.
const Schema = `
CREATE TABLE registry_revisions (
 id INTEGER PRIMARY KEY,
 imported_at TEXT NOT NULL,
 systems_json TEXT NOT NULL CHECK(json_valid(systems_json))
);
CREATE TRIGGER registry_revisions_no_update BEFORE UPDATE ON registry_revisions
BEGIN SELECT RAISE(ABORT, 'registry revisions are immutable'); END;
CREATE TRIGGER registry_revisions_no_delete BEFORE DELETE ON registry_revisions
BEGIN SELECT RAISE(ABORT, 'registry revisions are immutable'); END;
`

var ErrInvalidImport = errors.New("invalid System Registry import")

var resource = access.Resource{ID: "registry", Scope: "local"}

const maxImportBytes = 1 << 20

type Owner struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type System struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Aliases         []string `json:"aliases"`
	Description     string   `json:"description"`
	Keywords        []string `json:"keywords"`
	PrimaryOwner    Owner    `json:"primary_owner"`
	AlternateOwners []Owner  `json:"alternate_owners"`
}

type Revision struct {
	ID         int64    `json:"id"`
	ImportedAt string   `json:"imported_at"`
	Systems    []System `json:"systems"`
}

// Import creates a revision even when the submitted Registry is identical.
// An explicit ID identifies an existing system or owner across a rename.
func Import(ctx context.Context, db *store.DB, actor access.Actor, input io.Reader) (Revision, error) {
	if err := access.Check(ctx, db, actor, "manage", resource, false); err != nil {
		return Revision{}, err
	}
	blob, err := io.ReadAll(io.LimitReader(input, maxImportBytes+1))
	if err != nil {
		return Revision{}, err
	}
	if len(blob) > maxImportBytes {
		return Revision{}, fmt.Errorf("%w: size exceeds %d bytes", ErrInvalidImport, maxImportBytes)
	}
	var payload struct {
		Systems []System `json:"systems"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(blob)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return Revision{}, fmt.Errorf("%w: %v", ErrInvalidImport, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Revision{}, fmt.Errorf("%w: expected one JSON document", ErrInvalidImport)
	}
	if len(payload.Systems) == 0 {
		return Revision{}, fmt.Errorf("%w: systems must contain at least one system", ErrInvalidImport)
	}
	revision := Revision{ImportedAt: time.Now().UTC().Format(time.RFC3339Nano), Systems: payload.Systems}
	err = db.Write(ctx, func(tx *sql.Tx) error {
		previous, err := scan(tx.QueryRowContext(ctx, latest))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := normalize(revision.Systems, previous.Systems); err != nil {
			return err
		}
		systems, err := json.Marshal(revision.Systems)
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `INSERT INTO registry_revisions (imported_at, systems_json) VALUES (?, ?) RETURNING id`, revision.ImportedAt, systems).Scan(&revision.ID)
	})
	if err != nil {
		return Revision{}, err
	}
	return revision, nil
}

func Latest(ctx context.Context, db *store.DB, actor access.Actor) (Revision, error) {
	if err := access.Check(ctx, db, actor, "read", resource, false); err != nil {
		return Revision{}, err
	}
	return scan(db.Read.QueryRowContext(ctx, latest))
}

// LatestTx reads the current Registry revision at the Case commit snapshot.
// The caller performs its audited access check before opening the transaction.
func LatestTx(ctx context.Context, tx *sql.Tx, actor access.Actor) (Revision, error) {
	if !access.Allowed(actor, "read", resource) {
		return Revision{}, access.ErrDenied
	}
	return scan(tx.QueryRowContext(ctx, latest))
}

const latest = `SELECT ` + columns + ` FROM registry_revisions ORDER BY id DESC LIMIT 1`

func Get(ctx context.Context, db *store.DB, actor access.Actor, revision int64) (Revision, error) {
	if err := access.Check(ctx, db, actor, "read", resource, false); err != nil {
		return Revision{}, err
	}
	return scan(db.Read.QueryRowContext(ctx, `SELECT `+columns+` FROM registry_revisions WHERE id = ?`, revision))
}

const columns = `id, imported_at, systems_json`

func scan(row *sql.Row) (Revision, error) {
	var r Revision
	var systems []byte
	if err := row.Scan(&r.ID, &r.ImportedAt, &systems); err != nil {
		return Revision{}, err
	}
	if err := json.Unmarshal(systems, &r.Systems); err != nil {
		return Revision{}, err
	}
	return r, nil
}

func normalize(systems, previous []System) error {
	priorSystems := make(map[string]string)
	priorOwners := make(map[string]string)
	for _, s := range previous {
		priorSystems[normalizedName(s.Name)] = s.ID
		priorOwners[normalizedName(s.PrimaryOwner.Name)] = s.PrimaryOwner.ID
		for _, owner := range s.AlternateOwners {
			priorOwners[normalizedName(owner.Name)] = owner.ID
		}
	}
	systemIDs := make(map[string]bool)
	systemNames := make(map[string]bool)
	ownerNames := make(map[string]string)
	ownerIDs := make(map[string]string)
	for i := range systems {
		s := &systems[i]
		if err := identifier("sys", &s.ID, &s.Name, priorSystems); err != nil {
			return fmt.Errorf("system %d: %w", i+1, err)
		}
		name := normalizedName(s.Name)
		if systemIDs[s.ID] || systemNames[name] {
			return fmt.Errorf("%w: duplicate system at entry %d", ErrInvalidImport, i+1)
		}
		systemIDs[s.ID], systemNames[name] = true, true
		s.Aliases = cleanList(s.Aliases)
		s.Keywords = cleanList(s.Keywords)
		s.Description = strings.TrimSpace(s.Description)
		if s.AlternateOwners == nil {
			s.AlternateOwners = []Owner{}
		}
		seen := make(map[string]bool)
		owners := []*Owner{&s.PrimaryOwner}
		for j := range s.AlternateOwners {
			owners = append(owners, &s.AlternateOwners[j])
		}
		for _, owner := range owners {
			if err := identifier("owner", &owner.ID, &owner.Name, priorOwners); err != nil {
				return fmt.Errorf("owner for system %d: %w", i+1, err)
			}
			name := normalizedName(owner.Name)
			if seen[owner.ID] || (ownerNames[name] != "" && ownerNames[name] != owner.ID) || (ownerIDs[owner.ID] != "" && ownerIDs[owner.ID] != name) {
				return fmt.Errorf("%w: duplicate or inconsistent owner for system %d", ErrInvalidImport, i+1)
			}
			seen[owner.ID], ownerNames[name], ownerIDs[owner.ID] = true, owner.ID, name
		}
	}
	return nil
}

var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@-]{0,127}$`)

func identifier(prefix string, id, name *string, previous map[string]string) error {
	*name = strings.TrimSpace(*name)
	if *name == "" {
		return fmt.Errorf("%w: missing %s name", ErrInvalidImport, prefix)
	}
	key := normalizedName(*name)
	if prior := previous[key]; prior != "" {
		if *id != "" && *id != prior {
			return fmt.Errorf("%w: %s ID conflicts with previous revision", ErrInvalidImport, prefix)
		}
		*id = prior
	}
	if *id == "" {
		hash := sha256.Sum256([]byte(key))
		*id = fmt.Sprintf("%s-%x", prefix, hash[:16])
	}
	if !validID.MatchString(*id) {
		return fmt.Errorf("%w: invalid %s ID", ErrInvalidImport, prefix)
	}
	return nil
}

func normalizedName(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

func cleanList(input []string) []string {
	items := make([]string, 0, len(input))
	seen := make(map[string]bool)
	for _, item := range input {
		item = strings.TrimSpace(item)
		key := normalizedName(item)
		if key != "" && !seen[key] {
			items = append(items, item)
			seen[key] = true
		}
	}
	return items
}
