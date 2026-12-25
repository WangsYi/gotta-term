package agentproto

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Supported Artifact.Kind values.
const (
	ArtifactMarkdown = "markdown"
	ArtifactHTML     = "html"
	ArtifactSVG      = "svg"
	ArtifactDiagram  = "diagram"
	ArtifactCode     = "code"
)

// ArtifactVersion captures one immutable revision of a session artifact.
type ArtifactVersion struct {
	Version   int       `json:"version"`
	Content   string    `json:"content"`
	Summary   string    `json:"summary,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// ArtifactAnnotation records a user review comment anchored to a line or quote
// inside an artifact.
type ArtifactAnnotation struct {
	ID        string    `json:"id"`
	Line      int       `json:"line,omitempty"`
	Quote     string    `json:"quote,omitempty"`
	Comment   string    `json:"comment"`
	Resolved  bool      `json:"resolved,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Artifact is a versioned, annotatable deliverable produced during an agent
// session (Markdown document, HTML page, SVG graphic, diagram, or code snippet).
type Artifact struct {
	ID          string               `json:"id"`
	Title       string               `json:"title"`
	Kind        string               `json:"kind"` // "markdown"|"html"|"svg"|"diagram"|"code"
	Lang        string               `json:"lang,omitempty"`
	Content     string               `json:"content"`
	Summary     string               `json:"summary,omitempty"`
	Version     int                  `json:"version"`
	Versions    []ArtifactVersion    `json:"versions,omitempty"`
	Annotations []ArtifactAnnotation `json:"annotations,omitempty"`
	CreatedAt   time.Time            `json:"created_at"`
	UpdatedAt   time.Time            `json:"updated_at"`
}

func normalizeArtifactKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case ArtifactMarkdown, "md":
		return ArtifactMarkdown
	case ArtifactHTML, "htm":
		return ArtifactHTML
	case ArtifactSVG:
		return ArtifactSVG
	case ArtifactDiagram, "mermaid":
		return ArtifactDiagram
	case ArtifactCode:
		return ArtifactCode
	default:
		return ArtifactMarkdown
	}
}

func cloneArtifact(a Artifact) Artifact {
	cp := a
	if len(a.Versions) > 0 {
		cp.Versions = append([]ArtifactVersion(nil), a.Versions...)
	}
	if len(a.Annotations) > 0 {
		cp.Annotations = append([]ArtifactAnnotation(nil), a.Annotations...)
	}
	return cp
}

func cloneArtifacts(src []Artifact) []Artifact {
	if len(src) == 0 {
		return nil
	}
	out := make([]Artifact, len(src))
	for i, a := range src {
		out[i] = cloneArtifact(a)
	}
	return out
}

// UpsertArtifact creates a new session artifact or appends a v(N+1) version to
// an existing artifact matching id.
func (s *Session) UpsertArtifact(id, title, kind, lang, content, summary string) Artifact {
	if s == nil {
		return Artifact{}
	}
	id = strings.TrimSpace(id)
	title = strings.TrimSpace(title)
	rawKind := strings.TrimSpace(kind)
	normKind := normalizeArtifactKind(rawKind)
	lang = strings.TrimSpace(lang)
	summary = strings.TrimSpace(summary)

	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		res, err := pr.Action(context.Background(), ProxyActionRequest{
			Action: "upsert_artifact",
			Artifact: &Artifact{
				ID:      id,
				Title:   title,
				Kind:    rawKind,
				Lang:    lang,
				Content: content,
				Summary: summary,
			},
		})
		if err == nil && res != nil && res.Artifact != nil {
			return cloneArtifact(*res.Artifact)
		}
		return Artifact{}
	}

	now := time.Now()
	idx := -1
	if id != "" {
		for i := range s.snap.Artifacts {
			if s.snap.Artifacts[i].ID == id {
				idx = i
				break
			}
		}
	}
	var out Artifact
	if idx >= 0 {
		art := &s.snap.Artifacts[idx]
		if title != "" {
			art.Title = title
		}
		if rawKind != "" {
			art.Kind = normKind
		}
		if lang != "" {
			art.Lang = lang
		}
		nextVer := art.Version + 1
		if len(art.Versions) >= nextVer {
			nextVer = len(art.Versions) + 1
		}
		if nextVer < 1 {
			nextVer = 1
		}
		art.Version = nextVer
		art.Content = content
		art.Summary = summary
		art.UpdatedAt = now
		art.Versions = append(art.Versions, ArtifactVersion{
			Version:   nextVer,
			Content:   content,
			Summary:   summary,
			CreatedAt: now,
		})
		out = cloneArtifact(*art)
	} else {
		s.seq++
		if id == "" {
			id = fmt.Sprintf("art-%d", s.seq)
		}
		if title == "" {
			title = id
		}
		art := Artifact{
			ID:      id,
			Title:   title,
			Kind:    normKind,
			Lang:    lang,
			Content: content,
			Summary: summary,
			Version: 1,
			Versions: []ArtifactVersion{
				{
					Version:   1,
					Content:   content,
					Summary:   summary,
					CreatedAt: now,
				},
			},
			CreatedAt: now,
			UpdatedAt: now,
		}
		s.snap.Artifacts = append(s.snap.Artifacts, art)
		out = cloneArtifact(art)
	}
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()
	return out
}

// AddArtifactAnnotation attaches a review annotation (optionally anchored to a
// line number and/or quoted snippet) to the artifact identified by artifactID.
func (s *Session) AddArtifactAnnotation(artifactID string, line int, quote, comment string) (ArtifactAnnotation, bool) {
	if s == nil {
		return ArtifactAnnotation{}, false
	}
	artifactID = strings.TrimSpace(artifactID)
	quote = strings.TrimSpace(quote)
	comment = strings.TrimSpace(comment)
	if artifactID == "" || comment == "" {
		return ArtifactAnnotation{}, false
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		res, err := pr.Action(context.Background(), ProxyActionRequest{
			Action:     "add_artifact_annotation",
			ArtifactID: artifactID,
			IntVal:     line,
			Quote:      quote,
			Text:       comment,
		})
		if err == nil && res != nil && res.BoolVal && res.Annotation != nil {
			return *res.Annotation, true
		}
		return ArtifactAnnotation{}, false
	}

	idx := -1
	for i := range s.snap.Artifacts {
		if s.snap.Artifacts[i].ID == artifactID {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return ArtifactAnnotation{}, false
	}
	now := time.Now()
	s.seq++
	ann := ArtifactAnnotation{
		ID:        fmt.Sprintf("ann-%d", s.seq),
		Line:      line,
		Quote:     quote,
		Comment:   comment,
		CreatedAt: now,
	}
	s.snap.Artifacts[idx].Annotations = append(s.snap.Artifacts[idx].Annotations, ann)
	s.snap.Artifacts[idx].UpdatedAt = now
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()
	return ann, true
}

// ResolveArtifactAnnotation marks an annotation on artifactID as resolved.
func (s *Session) ResolveArtifactAnnotation(artifactID, annID string) bool {
	if s == nil {
		return false
	}
	artifactID = strings.TrimSpace(artifactID)
	annID = strings.TrimSpace(annID)
	if artifactID == "" || annID == "" {
		return false
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		res, err := pr.Action(context.Background(), ProxyActionRequest{
			Action:       "resolve_artifact_annotation",
			ArtifactID:   artifactID,
			AnnotationID: annID,
		})
		return err == nil && res != nil && res.BoolVal
	}

	for i := range s.snap.Artifacts {
		if s.snap.Artifacts[i].ID != artifactID {
			continue
		}
		for j := range s.snap.Artifacts[i].Annotations {
			if s.snap.Artifacts[i].Annotations[j].ID == annID {
				if !s.snap.Artifacts[i].Annotations[j].Resolved {
					s.snap.Artifacts[i].Annotations[j].Resolved = true
					s.snap.Artifacts[i].UpdatedAt = time.Now()
					s.rev.Add(1)
					s.mu.Unlock()
					s.notifyChange()
					return true
				}
				s.mu.Unlock()
				return true
			}
		}
		break
	}
	s.mu.Unlock()
	return false
}

// Artifacts returns a deep-cloned slice of all deliverables stored on the session.
func (s *Session) Artifacts() []Artifact {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneArtifacts(s.snap.Artifacts)
}
