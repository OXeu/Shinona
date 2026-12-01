package run

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

var diagnosticCredentials = regexp.MustCompile(
	`(?i)(\b(?:api[ _-]?key|client[ _-]?secret|access[ _-]?token|refresh[ _-]?token|authorization)\b` +
		`["']?\s*[:=]\s*["']?(?:(?:bearer|basic)[ \t]+)?|\b(?:bearer|basic)[ \t]+)[^\s"',;&}\]]+`,
)

func failureDetails(err error) string {
	const limit = 4096
	details := strings.ToValidUTF8(strings.TrimSpace(diagnosticCredentials.ReplaceAllString(err.Error(), "${1}[redacted]")), "�")
	if len(details) > limit {
		end := limit
		for !utf8.RuneStart(details[end]) {
			end--
		}
		details = details[:end] + "…"
	}
	return details
}

func turnFailureReason(ctx context.Context, err error) string {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, ErrModelIdle):
		return "model_idle"
	case errors.Is(err, ErrModelResponse), errors.Is(err, ErrModelConfig):
		return "model"
	case errors.Is(err, errWorkspaceSetup), errors.Is(err, ErrPolicy):
		return "sandbox"
	default:
		return ""
	}
}
