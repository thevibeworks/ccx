package parser

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func DiscoverProjects(projectsDir string) ([]*Project, error) {
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var files []string
	for _, entry := range entries {
		if entry.IsDir() {
			for _, file := range sessionFiles(filepath.Join(projectsDir, entry.Name())) {
				files = append(files, file)
				files = append(files, SubagentFiles(file)...)
			}
		}
	}
	WarmMeta(files, func(file string) (*Session, bool) {
		if isAgentFile(file) {
			return quickAgentEntry(file)
		}
		return quickParseListableSession(file, filepath.Base(file), filepath.Dir(file)), true
	})

	var projects []*Project
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		encodedName := entry.Name()
		projectPath := filepath.Join(projectsDir, encodedName)

		sessions, err := DiscoverProjectSessions(projectPath)
		if err != nil {
			continue
		}
		if len(sessions) == 0 {
			continue
		}

		info, _ := entry.Info()
		lastMod := info.ModTime()
		if len(sessions) > 0 {
			lastMod = sessions[0].EndTime
		}

		project := &Project{
			Name:         GetProjectDisplayName(encodedName),
			EncodedName:  encodedName,
			Path:         projectPath,
			Sessions:     sessions,
			LastModified: lastMod,
		}
		projects = append(projects, project)
	}

	sort.Slice(projects, func(i, j int) bool {
		return projects[i].LastModified.After(projects[j].LastModified)
	})

	return projects, nil
}

// sessionFiles lists the main session transcripts of one project
// directory. Subagent transcripts (agent-*.jsonl) belong to a session
// and are never listed on their own.
func sessionFiles(projectPath string) []string {
	entries, err := os.ReadDir(projectPath)
	if err != nil {
		return nil
	}
	var files []string
	for _, entry := range entries {
		if !entry.IsDir() && isSessionFile(entry.Name()) {
			files = append(files, filepath.Join(projectPath, entry.Name()))
		}
	}
	return files
}

func isSessionFile(name string) bool {
	return strings.HasSuffix(name, ".jsonl") && !strings.HasPrefix(name, "agent-")
}

func DiscoverProjectSessions(projectPath string) ([]*Session, error) {
	entries, err := os.ReadDir(projectPath)
	if err != nil {
		return nil, err
	}

	// A session that started subagents has a directory of its own name.
	hasDir := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() {
			hasDir[entry.Name()] = true
		}
	}
	list := func(s *Session) *Session {
		if hasDir[s.ID] {
			sum := cachedAgentUsage(s.FilePath)
			s.Stats.Agents, s.Models, s.Spent, s.AgentsAt = sum.Used, s.Models.With(sum.Models), s.Spent.With(sum.Spent), sum.Written
		}
		return s
	}

	var sessions []*Session
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !isSessionFile(name) {
			continue
		}

		sessionPath := filepath.Join(projectPath, name)

		info, err := entry.Info()
		if err != nil {
			continue
		}
		if cached, hit := MetaLookup(sessionPath, info.ModTime(), info.Size()); hit {
			if cached != nil {
				sessions = append(sessions, list(cached))
			}
			continue
		}

		session := quickParseListableSession(sessionPath, name, projectPath)
		MetaStore(sessionPath, info.ModTime(), info.Size(), session)
		if session != nil {
			sessions = append(sessions, list(session))
		}
	}
	FlushMetaCache()

	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].EndTime.After(sessions[j].EndTime)
	})

	return sessions, nil
}

// quickParseListableSession runs the metadata quick-parse and applies
// the listability rules (skip empty/no-summary/warmup files). Returns
// nil when the file should not appear in session lists — a result the
// metadata cache records so skipped files aren't re-scanned every
// discovery pass.
func quickParseListableSession(sessionPath, fileName, projectPath string) *Session {
	summary, startTime, endTime, stats, meta := quickParseSession(sessionPath)
	if summary == "(no summary)" && meta.Title != "" {
		summary = meta.Title
	}
	if summary == "" || summary == "(no summary)" {
		return nil
	}
	if strings.ToLower(summary) == "warmup" {
		return nil
	}

	session := &Session{
		ID:          strings.TrimSuffix(fileName, ".jsonl"),
		FilePath:    sessionPath,
		ProjectName: filepath.Base(projectPath),
		Summary:     summary,
		StartTime:   startTime,
		EndTime:     endTime,
		Stats:       stats,
		Slug:        meta.Slug,
		Title:       meta.Title,
		Version:     meta.Version,
		GitBranch:   meta.GitBranch,
		CWD:         meta.CWD,
		Model:       meta.Model,
		Shape:       meta.Shape,
		Models:      meta.Models,
		Spent:       meta.Spent,
		Accounts:    meta.Accounts,
	}
	meta.Standing.Put(session)
	return session
}

func FindProject(projectsDir, name string) (*Project, error) {
	projects, err := DiscoverProjects(projectsDir)
	if err != nil {
		return nil, err
	}

	name = strings.ToLower(name)
	for _, p := range projects {
		if strings.ToLower(p.Name) == name || strings.ToLower(p.EncodedName) == name {
			return p, nil
		}
		if strings.Contains(strings.ToLower(p.Name), name) {
			return p, nil
		}
	}
	return nil, nil
}

// FindSession finds a session by its id, or by the start of it, in one project
// or in all of them. A start that fits several is an AmbiguousSessionError.
func FindSession(projectsDir, projectName, sessionID string) (*Session, error) {
	// A URL names the directory exactly. Looking there first opens a
	// session without waiting for the rest of the store to be read.
	if projectName != "" && projectName == filepath.Base(projectName) && !strings.HasPrefix(projectName, ".") {
		if sessions, err := DiscoverProjectSessions(filepath.Join(projectsDir, projectName)); err == nil {
			if s, err := FindSessionByID(sessions, sessionID); s != nil || err != nil {
				return s, err
			}
		}
	}

	if projectName != "" {
		project, err := FindProject(projectsDir, projectName)
		if err != nil || project == nil {
			return nil, err
		}
		return FindSessionByID(project.Sessions, sessionID)
	}

	projects, err := DiscoverProjects(projectsDir)
	if err != nil {
		return nil, err
	}
	return FindSessionByID(AllSessions(projects), sessionID)
}

// AllSessions is every session of the projects.
func AllSessions(projects []*Project) []*Session {
	var all []*Session
	for _, p := range projects {
		if p != nil {
			all = append(all, p.Sessions...)
		}
	}
	return all
}

// FindSessionFiles returns the transcripts whose id starts with prefix,
// by file name: a transcript is named after its session.
func FindSessionFiles(projectsDir, prefix string) []SessionFile {
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil
	}
	var found []SessionFile
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		for _, file := range sessionFiles(filepath.Join(projectsDir, entry.Name())) {
			if id := strings.TrimSuffix(filepath.Base(file), ".jsonl"); strings.HasPrefix(id, prefix) {
				found = append(found, SessionFile{ID: id, Path: file})
			}
		}
	}
	return found
}
