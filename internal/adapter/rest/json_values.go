package rest

import "github.com/OXeu/shinona/internal/sandbox"

func stringValue(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

func nonNilSlice[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

func optionalPolicy(value sandbox.Policy) *sandbox.Policy {
	if value == "" {
		return nil
	}
	return &value
}
