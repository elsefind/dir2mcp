package ingest

import (
	"strings"

	"github.com/elsefind/dir2mcp/internal/model"
)

// This file records SPEC §8.2.4 decoded_by (spec 0.115.0, dir2mcp #1165): the
// "<profile>|<model>" of the STT profile that decoded a machine transcript.
//
// Under a route, provider and model on the transcript name the active STT
// identity (§8.6.7), because they anchor the derivation identity: a routed
// transcript that named its route there would look stale on every scan and be
// decoded again. A reader that named the engine from them showed the default
// model for text a routed checkpoint decoded. decoded_by names that checkpoint.
//
// It is NOT part of the derivation identity (transcriptIdentityFromMeta does
// not read it), so an upgrade decodes and embeds nothing again. It is rebuilt
// on every write of the transcript from the record the decode left: the item
// route record and the window coverage, both of which the transcript cache
// keeps beside the text and restores on a hit. The model each profile binds
// comes from the resolved route table, which joins the transcript cache key,
// so a cache hit always rebuilds the value the decode had.

// applyDecodedByMeta stamps decoded_by onto a machine STT transcript's meta. It
// runs after applyWindowLanguageMeta and applyItemRouteMeta, on the record of
// the decode that produced the text, so a retry or a re-derivation sets it
// again or removes it.
func (s *Service) applyDecodedByMeta(meta *transcriptMeta, coverage *TranscriptCoverage, rec *itemRoute) {
	meta.DecodedBy = s.decodedBy(coverage, rec)
}

// decodedBy is the profile and model that decoded the whole transcript, or ""
// when no one profile did or the record does not name its model exactly.
//
//   - Under window scope, with a coverage.languages record: the route every
//     entry names, when all name the same one. A no-speech range has an entry,
//     so it counts; a refused range has none, so it does not.
//   - Under window scope with no coverage record (the duration probe failed,
//     so the recording went to the default profile in one unscoped request):
//     the default profile.
//   - Under item scope with a route record: the route. After a fallback it is
//     route_fallback_by, the default profile that decoded the fallback text.
//   - Under item scope with no route record (no identifier, an operator pin,
//     or an identifier that gave no signal): the default profile, which the
//     pin already selects (§8.2.1, resolveSTTProfile).
func (s *Service) decodedBy(coverage *TranscriptCoverage, rec *itemRoute) string {
	if s.windowScoped() && coverage != nil {
		route, ok := soleCoverageRoute(coverage.Languages)
		if !ok {
			return ""
		}
		return s.routeDecodedBy(route)
	}
	if rec != nil {
		if by, ok := completeIdentity(rec.FallbackBy); ok && rec.FallbackFrom != "" {
			return by
		}
		return s.routeDecodedBy(rec.Route)
	}
	return s.routeDecodedBy(s.sttProvider)
}

// completeIdentity reports whether a "<profile>|<model>" stamp names both
// halves. route_fallback_by is stamped from the default profile even when it
// has no stt_model ("whisper|"), and decoded_by MUST NOT carry a model it does
// not know.
func completeIdentity(by string) (string, bool) {
	by = strings.TrimSpace(by)
	p, m, ok := strings.Cut(by, "|")
	return by, ok && strings.TrimSpace(p) != "" && strings.TrimSpace(m) != ""
}

// soleCoverageRoute returns the route every coverage.languages entry names,
// and false when there is no entry or the entries name different routes.
func soleCoverageRoute(entries []model.CoverageLanguage) (string, bool) {
	route := ""
	for i, e := range entries {
		r := strings.TrimSpace(e.Route)
		if r == "" || (i > 0 && r != route) {
			return "", false
		}
		route = r
	}
	return route, route != ""
}

// routeDecodedBy is "<profile>|<model>" for a profile that decoded text: the
// default profile and its model, or a route candidate and the model the
// resolved route table binds to it. It is "" when the model is not known
// exactly (a profile with no stt_model, or a route outside the table), because
// SPEC §8.2.4 forbids a guess.
func (s *Service) routeDecodedBy(profile string) string {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		return ""
	}
	if profile == strings.TrimSpace(s.sttProvider) {
		if m := strings.TrimSpace(s.sttModel); m != "" {
			return profile + "|" + m
		}
		return ""
	}
	for key, value := range s.languageRouteIDs {
		if key == identifierRouteKey {
			continue
		}
		if m, ok := model.RouteValueModel(value, profile); ok {
			return profile + "|" + m
		}
	}
	return ""
}
