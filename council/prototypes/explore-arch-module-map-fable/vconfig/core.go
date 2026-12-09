package vconfig

// Generic core exactly as Candidate 7 states it: one lifecycle
// draft -> validated -> previewed -> approved -> effective -> (rollback),
// immutable versions, atomic switch, audit. Artifact supplies ONLY Validate + Preview.

import (
	"errors"
	"fmt"
)

type State string

const (
	Draft, Validated, Previewed, Approved, Effective, Superseded State = "draft", "validated", "previewed", "approved", "effective", "superseded"
)

type Artifact interface {
	Validate(payload string) error
	Preview(payload string) string
}

type Version struct {
	ID       int
	Payload  string
	State    State
	Approver string
	Reason   string
	Report   string
}

type Store struct {
	art      Artifact
	versions []*Version
	current  int // id of effective version, 0 = none
	previous int
	Audit    []string
}

func New(a Artifact) *Store { return &Store{art: a} }

func (s *Store) get(id int) (*Version, error) {
	if id < 1 || id > len(s.versions) {
		return nil, errors.New("no such version")
	}
	return s.versions[id-1], nil
}
func (s *Store) log(f string, a ...any) { s.Audit = append(s.Audit, fmt.Sprintf(f, a...)) }

func (s *Store) NewDraft(actor, payload string) int {
	v := &Version{ID: len(s.versions) + 1, Payload: payload, State: Draft}
	s.versions = append(s.versions, v)
	s.log("%s draft v%d", actor, v.ID)
	return v.ID
}
func (s *Store) Validate(id int) error {
	v, err := s.get(id)
	if err != nil || v.State != Draft {
		return errors.New("bad state")
	}
	if err := s.art.Validate(v.Payload); err != nil {
		return err
	}
	v.State = Validated
	return nil
}
func (s *Store) Preview(id int) (string, error) {
	v, err := s.get(id)
	if err != nil || v.State != Validated {
		return "", errors.New("bad state")
	}
	v.Report = s.art.Preview(v.Payload)
	v.State = Previewed
	return v.Report, nil
}
func (s *Store) Approve(id int, actor, reason string) error {
	v, err := s.get(id)
	if err != nil || v.State != Previewed {
		return errors.New("bad state")
	}
	v.State, v.Approver, v.Reason = Approved, actor, reason
	s.log("%s approve v%d: %s", actor, id, reason)
	return nil
}
func (s *Store) Activate(id int, actor string) error {
	v, err := s.get(id)
	if err != nil || v.State != Approved {
		return errors.New("bad state")
	}
	if s.current != 0 {
		s.versions[s.current-1].State = Superseded
	}
	s.previous, s.current = s.current, id
	v.State = Effective
	s.log("%s activate v%d", actor, id)
	return nil
}
func (s *Store) Rollback(actor string) error {
	if s.previous == 0 {
		return errors.New("nothing to roll back to")
	}
	s.versions[s.current-1].State = Superseded
	s.versions[s.previous-1].State = Effective
	s.current, s.previous = s.previous, 0
	s.log("%s rollback to v%d", actor, s.current)
	return nil
}
func (s *Store) Current() (*Version, bool) {
	if s.current == 0 {
		return nil, false
	}
	return s.versions[s.current-1], true
}
func (s *Store) ByID(id int) (*Version, error) { return s.get(id) }
