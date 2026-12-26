package catalog

import (
	"testing"

	"github.com/thevibeworks/ccx/internal/parser"
)

func TestReviewsFoldUnderTheSessionTheyReviewed(t *testing.T) {
	project := func() []*parser.Project {
		return []*parser.Project{{Name: "p", Sessions: []*parser.Session{
			{ID: "work"},
			{ID: "r1", ReviewOf: "work"},
			{ID: "r2", ReviewOf: "work"},
			{ID: "orphan", ReviewOf: "not-here"},
			{ID: "self", ReviewOf: "self"},
		}}}
	}
	ids := func(sessions []*parser.Session) (out string) {
		for _, s := range sessions {
			out += s.ID + " "
		}
		return out
	}
	folded := ApplySessionQuery(project(), SessionQuery{Scope: ScopeAll, FoldReviews: true})
	if got := ids(folded); got != "work orphan self " {
		t.Errorf("rows = %q", got)
	}
	if folded[0].Stats.Reviews != 2 {
		t.Errorf("count = %d, want 2", folded[0].Stats.Reviews)
	}
	if one := ApplySessionQuery(project(), SessionQuery{Scope: ScopeAll, FoldReviews: true, Limit: 2}); ids(one) != "work orphan " {
		t.Errorf("the limit counts rows after folding, got %q", ids(one))
	}
	if all := ApplySessionQuery(project(), SessionQuery{Scope: ScopeAll}); len(all) != 5 {
		t.Errorf("a lookup must see every session, got %q", ids(all))
	}
}
