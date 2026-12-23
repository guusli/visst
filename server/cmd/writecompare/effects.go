package main

import (
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// effects is one side's normalized outcome as flat "path = value" lines:
// the response, the rows the request changed, sequences, Sidekiq jobs and
// other Redis keys. Two sides agree when their lines are equal. notes are
// Rails.cache entries, compared only when the case asks for it.
type effects struct {
	lines map[string]string
	notes map[string]string
}

func buildEffects(c Case, res response, db dbState, rs redisState, n *normalizer) effects {
	e := effects{lines: map[string]string{}, notes: map[string]string{}}
	e.addRows(c, db.changes, n)
	e.addSequences(db.sequences)
	e.addJobs(rs, n)
	e.addOtherKeys(rs, n)
	e.addResponse(c, res, n)
	e.dropIgnoredPaths(c.IgnorePaths)
	return e
}

// dropIgnoredPaths removes the lines matching a case's ignore_paths: a path
// as printed, where * stands for any text, and everything under it.
func (e effects) dropIgnoredPaths(patterns []string) {
	for _, pattern := range patterns {
		expression := regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + `($|[.\[ ])`)
		for _, lines := range []map[string]string{e.lines, e.notes} {
			for path := range lines {
				if expression.MatchString(path) {
					delete(lines, path)
				}
			}
		}
	}
}

func (e effects) addRows(c Case, changes []rowChange, n *normalizer) {
	ignored := map[string]bool{}
	for _, column := range c.IgnoreColumns {
		ignored[column] = true
	}
	type keyedChange struct {
		sortKey string
		change  rowChange
	}
	ordered := make([]keyedChange, len(changes))
	for i, change := range changes {
		sortKey := change.table + "\x00" + changeKind(change) + "\x00" + n.maskedText(rowOf(change))
		ordered[i] = keyedChange{sortKey: sortKey, change: change}
	}
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].sortKey < ordered[j].sortKey })
	for _, keyed := range ordered {
		e.addRow(keyed.change, ignored, n)
	}
}

func changeKind(change rowChange) string {
	switch {
	case change.before == nil:
		return "inserted"
	case change.after == nil:
		return "deleted"
	}
	return "updated"
}

func rowOf(change rowChange) map[string]any {
	if change.after != nil {
		return change.after
	}
	return change.before
}

func (e effects) addRow(change rowChange, ignored map[string]bool, n *normalizer) {
	kind := changeKind(change)
	prefix := fmt.Sprintf("db %s[%s]", change.table, n.uuids(change.key))
	switch kind {
	case "deleted":
		e.lines[prefix] = "deleted"
	case "inserted":
		e.lines[prefix] = "inserted"
		for _, column := range sortedKeys(change.after) {
			if !ignored[change.table+"."+column] {
				flatten(prefix+"."+column, n.value(change.after[column], true), e.lines)
			}
		}
	case "updated":
		e.addUpdate(prefix, change, ignored, n)
	}
}

func (e effects) addUpdate(prefix string, change rowChange, ignored map[string]bool, n *normalizer) {
	for _, column := range sortedKeys(change.after) {
		before, after := change.before[column], change.after[column]
		if ignored[change.table+"."+column] || reflect.DeepEqual(before, after) {
			continue
		}
		old, updated := map[string]string{}, map[string]string{}
		flatten(prefix+"."+column, n.value(before, false), old)
		flatten(prefix+"."+column, n.value(after, true), updated)
		for _, path := range unionKeys(old, updated) {
			if old[path] != updated[path] {
				e.lines[path] = orNone(old[path]) + " → " + orNone(updated[path])
			}
		}
	}
}

func orNone(value string) string {
	if value == "" {
		return "(none)"
	}
	return value
}

func (e effects) addSequences(sequences map[string]sequenceValue) {
	for name, value := range sequences {
		e.lines["db sequence "+name] = fmt.Sprintf("%d called=%v", value.lastValue, value.isCalled)
	}
}

func (e effects) addJobs(rs redisState, n *normalizer) {
	if len(rs.queues) > 0 {
		e.lines["sidekiq queues"] = strings.Join(rs.queues, ", ")
	}
	for _, queue := range sortedKeys(rs.queueJobs) {
		for i, job := range rs.queueJobs[queue] {
			prefix := fmt.Sprintf("sidekiq queue:%s[%d]", queue, i)
			e.lines[prefix] = jobClass(job)
			flatten(prefix, normalizeJob(job, n), e.lines)
		}
	}
	for _, set := range sortedKeys(rs.sortedSets) {
		for i, entry := range rs.sortedSets[set] {
			prefix := fmt.Sprintf("sidekiq %s[%d]", set, i)
			at, ok := n.instant(entry.at, true)
			if !ok {
				at = entry.at.Format("2006-01-02T15:04:05.000000Z")
			}
			e.lines[prefix] = jobClass(entry.job)
			e.lines[prefix+" at"] = at
			flatten(prefix, normalizeJob(entry.job, n), e.lines)
		}
	}
}

func jobClass(job any) string {
	if payload, ok := job.(map[string]any); ok {
		if wrapped, ok := payload["wrapped"].(string); ok {
			return wrapped
		}
		if class, ok := payload["class"].(string); ok {
			return class
		}
	}
	return "(job)"
}

// normalizeJob masks what Sidekiq makes up for every push: jid and its
// millisecond stamps. job_id (a new UUID) and Active Job's enqueued_at (now)
// are left to the normalizer.
func normalizeJob(job any, n *normalizer) any {
	payload, ok := job.(map[string]any)
	if !ok {
		return n.value(job, true)
	}
	masked := make(map[string]any, len(payload))
	for key, value := range payload {
		masked[key] = value
	}
	for _, key := range []string{"jid", "created_at", "enqueued_at"} {
		if _, ok := masked[key]; ok {
			masked[key] = "<" + key + ">"
		}
	}
	if args, ok := masked["args"].([]any); ok && len(args) == 1 {
		if data, ok := args[0].(map[string]any); ok && data["provider_job_id"] != nil {
			data["provider_job_id"] = "<provider_job_id>"
		}
	}
	return n.value(masked, true)
}

func (e effects) addOtherKeys(rs redisState, n *normalizer) {
	for _, key := range sortedKeys(rs.otherKeys) {
		e.lines["redis "+n.uuids(key)] = n.text(rs.otherKeys[key], true)
	}
	for _, key := range rs.cacheKeys {
		e.notes["rails.cache "+n.uuids(key)] = "written"
	}
}

func (e effects) addResponse(c Case, res response, n *normalizer) {
	e.lines["response status"] = strconv.Itoa(res.status)
	if mediaType, _, err := mime.ParseMediaType(res.header.Get("Content-Type")); err == nil {
		e.lines["response content-type"] = mediaType
	}
	if location := res.header.Get("Location"); location != "" {
		e.lines["response location"] = n.text(location, false)
	}
	for _, cookie := range (&http.Response{Header: res.header}).Cookies() {
		e.lines["response set-cookie "+cookie.Name] = cookieAttributes(cookie)
	}
	e.addBody(c, res.body, n)
}

var sameSiteNames = map[http.SameSite]string{
	http.SameSiteLaxMode: "lax", http.SameSiteStrictMode: "strict", http.SameSiteNoneMode: "none",
}

func cookieAttributes(c *http.Cookie) string {
	if c.MaxAge < 0 {
		return "deleted"
	}
	attributes := []string{"path=" + c.Path}
	if c.Domain != "" {
		attributes = append(attributes, "domain="+c.Domain)
	}
	if c.HttpOnly {
		attributes = append(attributes, "httponly")
	}
	if c.Secure {
		attributes = append(attributes, "secure")
	}
	if name, ok := sameSiteNames[c.SameSite]; ok {
		attributes = append(attributes, "samesite="+name)
	}
	if !c.Expires.IsZero() || c.MaxAge > 0 {
		attributes = append(attributes, "expires")
	}
	return strings.Join(attributes, "; ")
}

func (e effects) addBody(c Case, body []byte, n *normalizer) {
	if len(strings.TrimSpace(string(body))) == 0 {
		e.lines["body"] = "(empty)"
		return
	}
	parsed, err := decodeJSON(body)
	if err != nil {
		e.lines["body"] = n.text(string(body), false)
		return
	}
	lines := map[string]string{}
	flatten("body", n.value(parsed, false), lines)
	ignored := bodyIgnorePatterns(c.IgnoreBody)
	for path, value := range lines {
		if !ignoredBodyPath(path, ignored) {
			e.lines[path] = value
		}
	}
}

var arrayIndex = regexp.MustCompile(`\[\d+\]`)

func bodyIgnorePatterns(paths []string) []string {
	patterns := make([]string, len(paths))
	for i, path := range paths {
		patterns[i] = "body." + strings.TrimPrefix(path, ".")
	}
	return patterns
}

// ignoredBodyPath matches body.items[3].token against items[].token, and
// everything under an ignored path.
func ignoredBodyPath(path string, patterns []string) bool {
	generic := arrayIndex.ReplaceAllString(path, "[]")
	for _, pattern := range patterns {
		if generic == pattern || strings.HasPrefix(generic, pattern+".") || strings.HasPrefix(generic, pattern+"[") {
			return true
		}
	}
	return false
}

// flatten writes value as path = JSON lines, one per leaf.
func flatten(path string, value any, out map[string]string) {
	switch v := value.(type) {
	case map[string]any:
		if len(v) == 0 {
			out[path] = "{}"
		}
		for _, key := range sortedKeys(v) {
			flatten(path+"."+key, v[key], out)
		}
	case []any:
		if len(v) == 0 {
			out[path] = "[]"
		}
		for i, item := range v {
			flatten(fmt.Sprintf("%s[%d]", path, i), item, out)
		}
	default:
		out[path] = jsonText(v)
	}
}

func jsonText(v any) string {
	if number, ok := v.(json.Number); ok {
		return number.String()
	}
	var buf strings.Builder
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func unionKeys(a, b map[string]string) []string {
	seen := map[string]bool{}
	var keys []string
	for _, m := range []map[string]string{a, b} {
		for key := range m {
			if !seen[key] {
				seen[key] = true
				keys = append(keys, key)
			}
		}
	}
	sort.Strings(keys)
	return keys
}

// difference is one path where the sides disagree; a missing side is "".
type difference struct {
	path  string
	rails string
	goes  string
}

// compareLines lists the paths where the sides differ. A row or job that
// only one side has is listed once, without the lines under it.
func compareLines(rails, other map[string]string) []difference {
	var diffs []difference
	onlyOn := map[string]string{}
	for _, path := range unionKeys(rails, other) {
		if rails[path] == other[path] {
			continue
		}
		side := oneSide(rails[path], other[path])
		if side != "" && underOneSided(path, side, onlyOn) {
			continue
		}
		diffs = append(diffs, difference{path: path, rails: rails[path], goes: other[path]})
		if side != "" {
			onlyOn[path] = side
		}
	}
	return diffs
}

func oneSide(rails, other string) string {
	switch {
	case other == "":
		return railsSide
	case rails == "":
		return goSide
	}
	return ""
}

func underOneSided(path, side string, onlyOn map[string]string) bool {
	for prefix, prefixSide := range onlyOn {
		if prefixSide == side && (strings.HasPrefix(path, prefix+".") || strings.HasPrefix(path, prefix+" ")) {
			return true
		}
	}
	return false
}
