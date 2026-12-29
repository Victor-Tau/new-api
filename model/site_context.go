package model

import "context"

type siteContextKey struct{}

func WithSite(ctx context.Context, site *Site) context.Context {
	return context.WithValue(ctx, siteContextKey{}, site)
}

func RequestSite(ctx context.Context) *Site {
	site, _ := ctx.Value(siteContextKey{}).(*Site)
	return site
}
