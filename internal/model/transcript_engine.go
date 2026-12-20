package model

import "strings"

// This file holds the SPEC §8.2.4 reader rule for the engine of a transcript
// (spec 0.115.0, dir2mcp #1165). Under a language route, provider and model on
// a transcript meta_json name the active STT identity (§8.6.7), not the model
// that decoded the text. decoded_by names the decoding profile and model. A
// reader that names the engine of a transcript MUST use decoded_by when it is
// present, and otherwise SHOULD use the fallback order below. Every reader in
// this repository goes through TranscriptEngineMeta.Engines, so the order is
// defined once.

// TranscriptSourceSidecar is the transcript meta_json source of an authored
// subtitle (§8.6.4). It is not model-derived, so it names no engine.
const TranscriptSourceSidecar = "sidecar"

// TranscriptEngineMeta is the part of a transcript meta_json that names the
// engine that produced the text.
type TranscriptEngineMeta struct {
	Source            string              `json:"source"`
	DecodedBy         string              `json:"decoded_by"`
	Provider          string              `json:"provider"`
	Model             string              `json:"model"`
	TranslateProvider string              `json:"translate_provider"`
	TranslateModel    string              `json:"translate_model"`
	Route             string              `json:"route"`
	LanguageRoutes    string              `json:"language_routes"`
	Coverage          *TranscriptCoverage `json:"coverage"`
}

// Engines returns the engines that produced the text of the transcript, each
// as "<profile>/<model>", or the profile or model alone when the record holds
// only one of them. The order is the SPEC §8.2.4 reader order:
//
//  1. decoded_by, when it is present;
//  2. no engine for a sidecar, because its text is authored;
//  3. translate_provider and translate_model for a translation;
//  4. the route of each coverage.languages range under window scope, in
//     range order and without repeats;
//  5. route, when language_routes binds a model to that profile;
//  6. provider and model.
//
// A route in steps 4 and 5 carries its model only when the record binds one
// exactly: language_routes binds a model to the profile, or the profile is the
// one provider names (the default profile, whose model is model). A route that
// is not the default profile and has no bound model is named by its profile
// alone: provider and model would name another engine. No model is guessed.
// The result is nil when the record names no engine.
func (m TranscriptEngineMeta) Engines() []string {
	if by := strings.TrimSpace(m.DecodedBy); by != "" {
		return []string{renderDecodedBy(by)}
	}
	if strings.TrimSpace(m.Source) == TranscriptSourceSidecar {
		return nil
	}
	if p, mdl := strings.TrimSpace(m.TranslateProvider), strings.TrimSpace(m.TranslateModel); p != "" || mdl != "" {
		return nonEmpty(renderEngine(p, mdl))
	}
	if m.Coverage != nil && len(m.Coverage.Languages) > 0 {
		return m.rangeEngines()
	}
	if route := strings.TrimSpace(m.Route); route != "" {
		return nonEmpty(m.routeEngine(route))
	}
	return nonEmpty(renderEngine(strings.TrimSpace(m.Provider), strings.TrimSpace(m.Model)))
}

// rangeEngines names the engine of each coverage.languages range (step 4).
func (m TranscriptEngineMeta) rangeEngines() []string {
	var out []string
	seen := map[string]bool{}
	for _, entry := range m.Coverage.Languages {
		engine := m.routeEngine(strings.TrimSpace(entry.Route))
		if engine == "" || seen[engine] {
			continue
		}
		seen[engine] = true
		out = append(out, engine)
	}
	return out
}

// routeEngine renders one route with the model the record binds to it.
func (m TranscriptEngineMeta) routeEngine(route string) string {
	if route == "" {
		return ""
	}
	if mdl, ok := LanguageRoutesModel(m.LanguageRoutes, route); ok {
		return renderEngine(route, mdl)
	}
	if route == strings.TrimSpace(m.Provider) {
		return renderEngine(route, strings.TrimSpace(m.Model))
	}
	return route
}

// LanguageRoutesModel returns the model that a rendered language_routes value
// binds to profile, and whether it binds one. The value is a comma-separated
// list of "<language>=<candidates>" entries, and each candidate list is a
// "+"-joined list of "<profile>|<model>" items (§8.2.2, §8.2.3). The
// identifier entry ("@identifier=...") names the identifier, not a decoder,
// so it is not read.
//
// The rendering does not escape a model name, and it joins the derivation
// identity, so it stays as it is. A model name that holds a "," or a "+"
// therefore cannot be told from a separator: "ru=a|ckpt+punct|v2" is one
// candidate with the model "ckpt+punct|v2", or two candidates. The value binds
// a model only where it cannot be read two ways: the entry holds one
// candidate, and the next comma-separated part starts a new entry. Otherwise
// it binds none, and a reader names the profile alone. It never reports a
// model cut short. A transcript that records decoded_by does not need this.
func LanguageRoutesModel(languageRoutes, profile string) (string, bool) {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		return "", false
	}
	parts := strings.Split(languageRoutes, ",")
	for i, part := range parts {
		key, value, ok := strings.Cut(part, "=")
		if !ok || strings.HasPrefix(strings.TrimSpace(key), "@") {
			continue
		}
		mdl, ok := soleCandidateModel(value, profile)
		if !ok {
			continue
		}
		if i+1 < len(parts) && !strings.Contains(parts[i+1], "=") {
			// The next part has no key: it can be the rest of this model.
			return "", false
		}
		return mdl, true
	}
	return "", false
}

// soleCandidateModel returns the model of a candidate list that holds exactly
// one candidate, "<profile>|<model>", for profile. A list with a "+" can hold
// several candidates or one model with a "+" in its name, so it binds none. A
// candidate with no model (a profile that did not resolve) binds none.
func soleCandidateModel(value, profile string) (string, bool) {
	if strings.Contains(value, "+") {
		return "", false
	}
	name, mdl, ok := strings.Cut(value, "|")
	if !ok || strings.TrimSpace(name) != strings.TrimSpace(profile) {
		return "", false
	}
	if mdl = strings.TrimSpace(mdl); mdl != "" {
		return mdl, true
	}
	return "", false
}

// renderDecodedBy renders a decoded_by value ("<profile>|<model>") in the
// "<profile>/<model>" form the reports use.
func renderDecodedBy(by string) string {
	if p, mdl, ok := strings.Cut(by, "|"); ok {
		return renderEngine(strings.TrimSpace(p), strings.TrimSpace(mdl))
	}
	return by
}

// renderEngine is "<profile>/<model>", or whichever half is present.
func renderEngine(profile, mdl string) string {
	switch {
	case profile != "" && mdl != "":
		return profile + "/" + mdl
	case profile != "":
		return profile
	default:
		return mdl
	}
}

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}
