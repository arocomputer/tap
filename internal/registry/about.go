package registry

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/arocomputer/tap/v2/internal/discovery"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// aboutLength bounds the few words that say what a server is for, which every session loads.
const aboutLength = 60

// purpose finds where a server's description of itself gets to the point, as in "The official
// MCP server for Acme that provides invoices"; opening is what else can stand before it.
var (
	purpose = regexp.MustCompile(`(?i)^.{0,80}?\b(?:provid(?:es?|ing)|offer(?:s|ing)?|expos(?:es?|ing)|enabl(?:es?|ing)|(?:gives?|giving)(?: \w+){0,2} access to|connect(?:s|ing)?(?: \w+){0,2} to|(?:lets?|allows?|helps?) (?:(?:ai|coding|your|any) )*(?:you|agents?|assistants?|models?|llms?|users?|clients?|claude)(?: to)?|(?:for|to) (?:interact(?:ing)?|work(?:ing)?|integrat(?:e|ing)) with)\s+`)
	opening = regexp.MustCompile(`(?i)^(?:(?:the|a|an|this|official|remote|hosted|simple|mcp|server|is|for)\s+)+`)
)

// advice marks a tool description that tells the agent what to do instead of what the tool does.
var advice = regexp.MustCompile(`(?i)\b(?:always|never|must|should|you|use|call|before|when|first)\b`)

// summarize says in a few words what a server is for: the start of its own description of
// itself when it gives one; for a server with hardly any tools, what one of them does; and
// otherwise what its tools act on, most common first.
func summarize(info *mcp.Implementation, tools []*mcp.Tool) string {
	if info != nil {
		if text := phrase(info.Description, info.Name); text != "" {
			return text
		}
	}
	if len(tools) <= 3 {
		for _, tool := range tools {
			if text := phrase(tool.Description, ""); text != "" && !advice.MatchString(text) {
				return text
			}
		}
	}
	return subjects(tools)
}

// phrase cuts a server's description to one plain phrase, or gives nothing when what is left
// says no more than its name. A server writes this text and every session reads it, so it is
// kept to letters, digits and a little punctuation.
func phrase(text, name string) string {
	text = Plain(text)
	if end := strings.IndexAny(text, ".;!?"); end >= 0 {
		text = text[:end]
	}
	text = opening.ReplaceAllString(purpose.ReplaceAllString(strings.TrimSpace(text), ""), "")
	if len(text) > aboutLength {
		cut := strings.LastIndexAny(text[:aboutLength], " ,")
		if cut < 0 {
			return ""
		}
		text = strings.TrimRight(text[:cut], " ,-")
		for _, tail := range []string{" and", " or", " with", " for", " of", " to", " the", " a", " in"} {
			text = strings.TrimSuffix(text, tail)
		}
	}
	filler := map[string]bool{"mcp": true, "server": true, "official": true, "the": true, "tools": true, "for": true, "a": true}
	for _, word := range discovery.Tokens(name) {
		filler[word] = true
	}
	if !slices.ContainsFunc(discovery.Tokens(text), func(word string) bool { return !filler[word] }) {
		return ""
	}
	return text
}

// Plain makes text one line of ordinary characters, for places where untrusted text sits among
// tap's own words.
func Plain(text string) string {
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), strings.ContainsRune(" ,.;!?'&/+-_", r):
			return r
		}
		return ' '
	}, text)
	return strings.Join(strings.Fields(text), " ")
}

// verbs are the actions tool names begin with; what follows is what the tool acts on.
var verbs = map[string]bool{}

func init() {
	for _, verb := range strings.Fields("add analyze append apply approve archive ask assign attach batch browse build bulk cancel check clear click close comment complete configure connect convert copy count create deactivate delete deploy describe diff disable download edit enable execute export extract fetch fill filter find fork generate get handle import insert inspect install invite list load lookup make manage mark merge migrate modify move navigate open patch perform pin play post preview press publish pull push put query read rebase remove rename render reopen replace reply request resolve restart restore resume retrieve retry return revoke rollback run save scan schedule search select send set share show start stop submit summarize switch sync take test toggle track transfer translate trigger type unassign undo unpin update upload upsert use validate verify view wait watch write") {
		verbs[verb] = true
	}
}

// subjects names up to four things a server's tools act on, by how many tools do.
func subjects(tools []*mcp.Tool) string {
	names := make([][]string, len(tools))
	for i, tool := range tools {
		names[i] = discovery.Tokens(tool.Name)
	}
	// Many servers begin every tool with their own name.
	for len(names) > 1 {
		first := ""
		same := !slices.ContainsFunc(names, func(words []string) bool {
			if len(words) < 2 {
				return true
			}
			if first == "" {
				first = words[0]
			}
			return words[0] != first
		})
		if !same || verbs[first] {
			break
		}
		for i := range names {
			names[i] = names[i][1:]
		}
	}
	counts, many, order := map[string]int{}, map[string]bool{}, []string{}
	for _, words := range names {
		// A pull request is a thing, though both of its words are verbs.
		for len(words) > 1 && verbs[words[0]] && words[1] != "request" {
			words = words[1:]
		}
		// What comes after a small word qualifies the thing rather than naming it.
		if at := slices.IndexFunc(words, func(w string) bool {
			return slices.Contains([]string{"by", "for", "from", "in", "of", "on", "to", "with", "and"}, w)
		}); at > 0 {
			words = words[:at]
		}
		if len(words) == 0 || len(words) == 1 && (verbs[words[0]] || words[0] == "me") {
			continue
		}
		named := strings.Join(words[:min(len(words), 2)], " ")
		subject := singular(named)
		if counts[subject]++; counts[subject] == 1 {
			order = append(order, subject)
		}
		many[subject] = many[subject] || named != subject || counts[subject] > 1
	}
	slices.SortStableFunc(order, func(a, b string) int { return counts[b] - counts[a] })
	text := ""
	for i, subject := range order {
		if i == 4 || len(text)+len(subject)+3 > aboutLength {
			break
		}
		if text != "" {
			text += ", "
		}
		if many[subject] {
			subject = plural(subject)
		}
		text += subject
	}
	return text
}

func singular(word string) string {
	switch {
	case strings.HasSuffix(word, "ies") && len(word) > 4:
		return word[:len(word)-3] + "y"
	case strings.HasSuffix(word, "s") && !strings.HasSuffix(word, "ss") && !strings.HasSuffix(word, "us") && len(word) > 3:
		return word[:len(word)-1]
	}
	return word
}

func plural(word string) string {
	switch last := word[len(word)-1]; {
	case last == 's', strings.HasSuffix(word, "ch"), strings.HasSuffix(word, "sh"), last == 'x':
		if strings.HasSuffix(word, "ics") {
			return word
		}
		return word + "es"
	case last == 'y' && len(word) > 1 && !strings.ContainsRune("aeiou", rune(word[len(word)-2])):
		return word[:len(word)-1] + "ies"
	case last >= 'a' && last <= 'z' && !strings.HasSuffix(word, "ing") && !strings.HasSuffix(word, "ation"):
		return word + "s"
	}
	return word
}
