// Package authz evaluates v3 library and label scopes and compiles them into SQL.
package authz

import "github.com/google/uuid"

type Role string

const (
	RoleUser    Role = "user"
	RoleManager Role = "manager"
	RoleAdmin   Role = "admin"
)

type LibraryScope struct {
	LibraryID                      uuid.UUID
	CanManage, DefaultLabelVisible bool
}

type LabelGate struct {
	LibraryID            *uuid.UUID
	LabelID, NamespaceID *int64
}

type LabelRule struct {
	LibraryID            *uuid.UUID
	LabelID, NamespaceID *int64
	Effect               string
}

// Label identifies an attached label and its current namespace (including the empty namespace).
type Label struct{ LabelID, NamespaceID int64 }

// UserPolicy is a snapshot. Treat it and its fields as immutable after Load.
// Rules are already restricted to this user and their groups. Struct literals
// also work without an index, e.g. for reference evaluations in tests.
type UserPolicy struct {
	UserID    uuid.UUID
	Role      Role
	Status    string
	Libraries map[uuid.UUID]LibraryScope
	Gates     []LabelGate
	Rules     []LabelRule
	index     map[uuid.UUID]visibility
}

type idSet map[int64]struct{}

type targets struct{ labels, namespaces idSet }

func (s *targets) add(label, ns *int64) {
	if label != nil {
		if s.labels == nil {
			s.labels = make(idSet)
		}
		s.labels[*label] = struct{}{}
	}
	if ns != nil {
		if s.namespaces == nil {
			s.namespaces = make(idSet)
		}
		s.namespaces[*ns] = struct{}{}
	}
}
func (s targets) matches(label, ns int64) bool {
	_, l := s.labels[label]
	_, n := s.namespaces[ns]
	return l || n
}

type visibility struct{ gated, allowed, denied targets }

func (p UserPolicy) visibility(lib uuid.UUID) visibility {
	if v, ok := p.index[lib]; ok {
		return v
	}
	var v visibility
	for _, g := range p.Gates {
		if g.LibraryID == nil || *g.LibraryID == lib {
			v.gated.add(g.LabelID, g.NamespaceID)
		}
	}
	for _, r := range p.Rules {
		if r.LibraryID != nil && *r.LibraryID != lib {
			continue
		}
		switch r.Effect {
		case "allow":
			v.allowed.add(r.LabelID, r.NamespaceID)
		case "deny":
			v.denied.add(r.LabelID, r.NamespaceID)
		}
	}
	return v
}
