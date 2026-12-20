package ingest

// Test seam for SPEC §8.2.4 decoded_by (dir2mcp #1165), for the tests/ tree
// (AGENTS.md: no new _test.go under internal/).

// TranscriptIdentityFromMetaForTest is the recorded §8.6.7 derivation identity
// of a stored transcript meta_json, the value the staleness gate compares.
func TranscriptIdentityFromMetaForTest(metaJSON string) (string, bool) {
	return transcriptIdentityFromMeta(metaJSON)
}
