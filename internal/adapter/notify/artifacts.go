package notify

import (
	"fmt"
	"net/url"
	"strings"
)

func (s *Service) bodyWithArtifacts(body string, artifacts []ArtifactSummary) string {
	if len(artifacts) == 0 {
		return body
	}
	var origin string
	if s.Origin != nil {
		origin = strings.TrimRight(s.Origin(), "/")
	}
	var message strings.Builder
	if body != "" {
		message.WriteString(body)
		message.WriteString("\n\n")
	}
	message.WriteString("Artifacts")
	for _, artifact := range artifacts {
		fmt.Fprintf(&message, "\n- %s (%d bytes", strings.Join(strings.Fields(artifact.Name), " "), artifact.SizeBytes)
		if !artifact.Persisted {
			message.WriteString(", live workspace")
		}
		message.WriteByte(')')
		if origin != "" && artifact.ID != "" {
			fmt.Fprintf(&message, "\n  %s/api/v1/artifacts/%s/download", origin, url.PathEscape(artifact.ID))
		}
	}
	return message.String()
}
