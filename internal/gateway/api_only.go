package gateway

import (
	"context"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/provider"
)

type apiOnlyAskKey struct{}

func apiOnlyAsk(ctx context.Context) context.Context {
	return context.WithValue(ctx, apiOnlyAskKey{}, true)
}

func apiOnlyAskOf(ctx context.Context) bool {
	v, _ := ctx.Value(apiOnlyAskKey{}).(bool)
	return v
}

func apiCandidateModel(p provider.Provider, model string) bool {
	if p.Account != nil || !p.On() || !slices.Contains(p.Models, model) {
		return false
	}
	if strings.TrimSpace(p.Key) != "" {
		return true
	}
	for _, k := range p.Keys {
		if !k.Off && strings.TrimSpace(k.Key) != "" && (k.Protocol == "" || k.Protocol == provider.Chat) {
			return true
		}
	}
	return false
}
