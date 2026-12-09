// Package access enforces explicit local roles and data grants.
package access

import (
	"context"
	"errors"
	"slices"

	"github.com/cyljacky02/fumeki/internal/audit"
	"github.com/cyljacky02/fumeki/internal/store"
)

type Action string

type Actor struct {
	ID     string   `json:"id"`
	Roles  []string `json:"roles"`
	Grants []string `json:"grants"`
}

type Resource struct{ ID, Scope string }

// Operator describes the roles and grants issued when the local operator signs in.
func Operator() Actor {
	return Actor{ID: "local-operator", Roles: []string{"operator", "reviewer", "reader"}, Grants: []string{"local", "mailbox"}}
}

func System() Actor {
	return Actor{ID: "mailops-worker", Roles: []string{"worker"}, Grants: []string{"local", "mailbox"}}
}

var ErrDenied = errors.New("access denied")

func Allowed(actor Actor, action Action, resource Resource) bool {
	if actor.ID == "" || resource.Scope == "" || !slices.Contains(actor.Grants, resource.Scope) {
		return false
	}
	switch action {
	case "work":
		return slices.Contains(actor.Roles, "worker")
	case "manage":
		return slices.Contains(actor.Roles, "operator")
	case "review":
		return slices.Contains(actor.Roles, "reviewer")
	case "read":
		return slices.Contains(actor.Roles, "reader") || slices.Contains(actor.Roles, "worker")
	default:
		return false
	}
}

func Check(ctx context.Context, db *store.DB, actor Actor, action Action, resource Resource, sensitive bool) error {
	allowed := Allowed(actor, action, resource)
	if allowed && !sensitive {
		return nil
	}
	outcome := "sensitive-read"
	if !allowed {
		outcome = "denied"
	}
	if err := audit.Append(context.WithoutCancel(ctx), db, audit.Record{Actor: actor.ID, Action: string(action), Scope: resource.Scope, Resource: resource.ID, Outcome: outcome}); err != nil {
		return err
	}
	if !allowed {
		return ErrDenied
	}
	return nil
}
