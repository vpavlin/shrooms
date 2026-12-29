package dns

import "strings"

// normalizedSuffixes deduplicates and trims leading/trailing dots from every
// suffix the resolver serves, falling back to DefaultSuffix when empty.
func normalizedSuffixes(suffix string, also []string) []string {
	out := make([]string, 0, len(also)+1)
	seen := map[string]bool{}
	for _, s := range append([]string{suffix}, also...) {
		s = strings.Trim(s, ".")
		if s == "" {
			s = DefaultSuffix
		}
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// routingDomains renders the `~domain` arguments for one link.
//
// Deduplicated and ordered, because a config already using the legacy suffix
// would otherwise register it twice — harmless to resolved, and confusing in
// `resolvectl status` and in anything that prints this command for a human to
// run.
func routingDomains(suffix string, also []string) []string {
	domains := normalizedSuffixes(suffix, also)
	out := make([]string, len(domains))
	for i, d := range domains {
		out[i] = "~" + d
	}
	return out
}

// quoted wraps each domain so a shell does not read `~` as a home directory.
func quoted(domains []string) []string {
	out := make([]string, 0, len(domains))
	for _, d := range domains {
		out = append(out, "'"+d+"'")
	}
	return out
}
