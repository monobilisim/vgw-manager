package ui

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

func atoi(s string) (int, error) {
	if s == "" {
		return 0, nil
	}
	return strconv.Atoi(s)
}

func prettyJSON(s string) string {
	var b bytes.Buffer
	if json.Indent(&b, []byte(s), "", "  ") != nil {
		return s
	}
	return b.String()
}

// policyStatements summarises each statement as effect, principal, actions, resources.
// Deny and unusual statements are summarised too; v shows the JSON.
func policyStatements(policy string) [][4]string {
	var doc struct {
		Statement []struct {
			Effect    string
			Principal json.RawMessage
			Action    json.RawMessage
			Resource  json.RawMessage
		}
	}
	if json.Unmarshal([]byte(policy), &doc) != nil {
		return [][4]string{{"unreadable", "", "", "v shows the JSON"}}
	}
	var out [][4]string
	for _, st := range doc.Statement {
		who := strings.Join(jsonStrings(st.Principal), ", ")
		if who == "*" {
			who = "anyone (*)"
		}
		actions := jsonStrings(st.Action)
		what := strings.Join(actions, ", ")
		if len(actions) > 1 {
			what = strconv.Itoa(len(actions)) + " actions"
		}
		res := jsonStrings(st.Resource)
		for i, r := range res {
			res[i] = strings.TrimPrefix(r, "arn:aws:s3:::")
		}
		out = append(out, [4]string{strings.ToLower(st.Effect), who, what, strings.Join(res, ", ")})
	}
	return out
}

// jsonStrings reads a string, a list of strings or {"AWS": ...} as a list.
func jsonStrings(raw json.RawMessage) []string {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		return many
	}
	var byType map[string]json.RawMessage
	if json.Unmarshal(raw, &byType) == nil {
		var out []string
		for _, v := range byType {
			out = append(out, jsonStrings(v)...)
		}
		return out
	}
	return nil
}
