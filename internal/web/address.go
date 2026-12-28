package web

import (
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

// The address of a session. A link names one session, so it opens that one
// or none: when the start of an id fits several, the page asks which, and a
// link that has the wrong workspace is sent to the right one. Nothing here
// takes the first match.

// shortest is the least of an id worth looking up.
const shortest = 4

// lookup finds what an id names in the snapshot: the exact id, or else every
// session that starts like it. The named workspace, when it has a match,
// settles which are meant.
func (s *snapshot) lookup(project, id string) []sessionEntry {
	var exact, starts []sessionEntry
	for _, p := range s.projects {
		for _, have := range p.Sessions {
			switch {
			case have.ID == id:
				exact = append(exact, sessionEntry{have, p})
			case len(id) >= shortest && parser.IDStarts(have.ID, id):
				starts = append(starts, sessionEntry{have, p})
			}
		}
	}
	found := exact
	if len(found) == 0 {
		found = starts
	}
	var here []sessionEntry
	for _, e := range found {
		if e.Project.EncodedName == project {
			here = append(here, e)
		}
	}
	if len(here) > 0 {
		return here
	}
	return found
}

// locate is lookup over what is on disk now: a session that began after the
// last scan is worth another one.
func locate(project, id string) []sessionEntry {
	if id == "" {
		return nil
	}
	if s := lib.get(freshWait); s != nil {
		if found := s.lookup(project, id); len(found) > 0 {
			return found
		}
	}
	<-lib.refresh(sessionProvider)
	if s := lib.get(-1); s != nil {
		return s.lookup(project, id)
	}
	return nil
}

// openSession answers for an address that is not the whole one: it goes to
// the session, asks which is meant, or says that there is none.
func openSession(w http.ResponseWriter, r *http.Request, project, id string, q url.Values) {
	query := ""
	if len(q) > 0 {
		query = "?" + q.Encode()
	}
	switch found := locate(project, id); len(found) {
	case 0:
		detail := locFrom(r).T("notfound.session_anywhere", clipID(id))
		renderNotFoundPage(w, r, "session", detail)
	case 1:
		http.Redirect(w, r, sessionURL(found[0].Project, found[0].Session)+query, http.StatusFound)
	default:
		p := newPage(r, "", "")
		p.Title = p.T("choose.title", clipID(id)) + " - ccx"
		stars, rows := starSet(), []sessionRow{}
		for _, e := range found {
			row := p.row(e, stars, false)
			row.Href, row.When = sessionURL(e.Project, e.Session)+query, p.age(e.Session.EndTime)
			row.Title, row.Note = e.Session.ID, row.Title // the id is what tells them apart
			if parent, name := workspaceName(e.Project); parent != "" {
				row.Workspace = parent + "/" + name
			}
			rows = append(rows, row)
		}
		p.Data = map[string]any{"ID": clipID(id), "Count": len(rows), "Rows": rows}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusMultipleChoices)
		_ = templates.ExecuteTemplate(w, "choose.html", p)
	}
}

func clipID(id string) string {
	if len(id) > 13 {
		return id[:13] + "…"
	}
	return id
}

var stepAddress = regexp.MustCompile(`^\d+(\.\d+)?$`)

// GET /s/<id>[/<3.4>]: a session by its id alone, or the start of it. For a
// status line or a script, which know the id and not how ccx names folders.
func handleShort(w http.ResponseWriter, r *http.Request) {
	id, at, _ := strings.Cut(strings.Trim(strings.TrimPrefix(r.URL.Path, "/s/"), "/"), "/")
	q := r.URL.Query()
	if stepAddress.MatchString(at) {
		q.Set("turn", at)
	}
	openSession(w, r, "", id, q)
}

// --- Who answers here ---

// Version is stamped by the command. It is on every page and in /api/about:
// several ccx can run on one machine, and they need not be the same one.
var Version = "dev"

var started = time.Now()

// About is what a server says about itself.
type About struct {
	Name    string    `json:"name"`
	Version string    `json:"version"`
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
	Homes   []string  `json:"homes"`
}

// GET /api/about. It waits for nothing, a first scan least of all.
func handleAbout(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, About{Name: "ccx", Version: Version, PID: os.Getpid(), Started: started, Homes: providerHomes})
}

// Server is the same for the menu.
func (p page) Server() map[string]string {
	homes := make([]string, len(providerHomes))
	for i, home := range providerHomes {
		homes[i] = tildePath(home)
	}
	return map[string]string{
		"Name": "ccx " + strings.TrimPrefix(Version, "v"),
		"Tip": tip("ccx", strings.TrimPrefix(Version, "v"),
			row{p.T("tip.since"), started.Format("2006-01-02 15:04"), ""},
			row{p.T("tip.pid"), itoa(os.Getpid()), ""},
			row{p.T("tip.reads"), strings.Join(homes, ", "), ""}),
	}
}

// findSession resolves an address for the parts of a page, which have it
// whole. The snapshot answers for sessions it knows; before the first scan
// is done the provider reads the one folder the address names.
func findSession(project, id string) (*parser.Session, error) {
	if s := lib.get(freshWait); s != nil {
		if found := s.lookup(project, id); len(found) == 1 {
			return found[0].Session, nil
		}
	}
	return sessionProvider.FindSession(project, id)
}
