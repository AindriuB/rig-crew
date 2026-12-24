package install

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/AindriuB/rig-crew/internal/plan"
)

func sortStrings(s []string) { sort.Strings(s) }

// parseRaw decodes one JSON value under the checks decodeObject applies, and
// returns it with its canonical bytes (sorted keys, no spacing).
func parseRaw(b []byte) (any, []byte, error) {
	if !utf8.Valid(b) {
		return nil, nil, fmt.Errorf("not valid UTF-8")
	}
	if err := checkSurrogates(b); err != nil {
		return nil, nil, err
	}
	chk := json.NewDecoder(bytes.NewReader(b))
	chk.UseNumber()
	if err := scanDup(chk); err != nil {
		return nil, nil, err
	}
	if _, err := chk.Token(); err != io.EOF {
		return nil, nil, fmt.Errorf("trailing data")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, nil, err
	}
	switch v.(type) {
	case map[string]any, bool, string:
	default:
		return nil, nil, fmt.Errorf("not a JSON object, bool or string")
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(normNums(v)); err != nil {
		return nil, nil, err
	}
	return v, bytes.TrimSpace(buf.Bytes()), nil
}

// canonRaw returns the canonical form of stored JSON with numbers normalised
// by value, so equal values give equal text, or the bytes as they are.
func canonRaw(b []byte) string {
	if _, canon, err := parseRaw(b); err == nil {
		return string(canon)
	}
	return string(b)
}

// rawIs reports whether the stored JSON equals v by value.
func rawIs(stored []byte, v any) bool {
	sv, _, err := parseRaw(stored)
	return err == nil && valEq(sv, v)
}

// valEq compares two decoded JSON values by value: numbers by their numeric
// value, so 1, 1.0 and 1e0 are equal.
func valEq(a, b any) bool { return reflect.DeepEqual(normNums(a), normNums(b)) }

// normNums returns v with every json.Number rewritten to one canonical text.
func normNums(v any) any {
	switch t := v.(type) {
	case json.Number:
		// Strip decimal zeroes and adjust the exponent without expanding it.
		mantissa, exponent, _ := strings.Cut(strings.ToLower(t.String()), "e")
		digits, negative := strings.CutPrefix(mantissa, "-")
		whole, fraction, _ := strings.Cut(digits, ".")
		digits = strings.TrimLeft(whole+fraction, "0")
		if digits == "" {
			return json.Number("0")
		}
		coefficient := strings.TrimRight(digits, "0")
		power := addExponent(exponent, int64(len(digits)-len(coefficient)-len(fraction)))
		if negative {
			coefficient = "-" + coefficient
		}
		if power != "0" {
			coefficient += "e" + power
		}
		return json.Number(coefficient)
	case map[string]any:
		m := make(map[string]any, len(t))
		for k, x := range t {
			m[k] = normNums(x)
		}
		return m
	case []any:
		a := make([]any, len(t))
		for i, x := range t {
			a[i] = normNums(x)
		}
		return a
	}
	return v
}

// addExponent returns exp+delta as canonical decimal text, in linear time:
// big.Int parses a long exponent in quadratic time. |delta| is at most the
// number's length.
func addExponent(exp string, delta int64) string {
	negative := strings.HasPrefix(exp, "-")
	mag := strings.TrimLeft(strings.TrimLeft(exp, "+-"), "0")
	sign := ""
	if negative {
		sign = "-"
	}
	if len(mag) <= 18 { // cannot overflow with delta added
		n, _ := strconv.ParseInt(sign+"0"+mag, 10, 64)
		return strconv.FormatInt(n+delta, 10)
	}
	// |exp| dwarfs delta, so the sign stays and only the magnitude moves.
	if negative {
		delta = -delta
	}
	digits := []byte(mag)
	carry := delta
	for i := len(digits) - 1; i >= 0 && carry != 0; i-- {
		n := int64(digits[i]-'0') + carry
		carry, n = n/10, n%10
		if n < 0 {
			carry, n = carry-1, n+10
		}
		digits[i] = byte('0' + n)
	}
	out := strings.TrimLeft(string(digits), "0")
	if carry > 0 {
		out = strconv.FormatInt(carry, 10) + string(digits)
	}
	return sign + out
}

// decodeObject parses a settings file. It refuses what Go cannot write back
// unchanged: bytes that are not UTF-8, a lone surrogate escape (decoded as
// U+FFFD) and a duplicate key at any level (the later one would win silently).
func decodeObject(b []byte) (map[string]any, error) {
	if !utf8.Valid(b) {
		return nil, fmt.Errorf("not valid UTF-8")
	}
	if err := checkSurrogates(b); err != nil {
		return nil, err
	}
	chk := json.NewDecoder(bytes.NewReader(b))
	chk.UseNumber()
	if err := scanDup(chk); err != nil {
		return nil, err
	}
	if _, err := chk.Token(); err != io.EOF {
		return nil, fmt.Errorf("trailing data")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber() // keep numbers exactly as written
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("not a JSON object")
	}
	return m, nil
}

// hex4 reads the four hex digits of a \u escape that starts at b[i:].
func hex4(b []byte, i int) (int, bool) {
	if i+4 > len(b) {
		return 0, false
	}
	n := 0
	for _, c := range b[i : i+4] {
		switch {
		case c >= '0' && c <= '9':
			n = n<<4 | int(c-'0')
		case c >= 'a' && c <= 'f':
			n = n<<4 | int(c-'a'+10)
		case c >= 'A' && c <= 'F':
			n = n<<4 | int(c-'A'+10)
		default:
			return 0, false
		}
	}
	return n, true
}

// checkSurrogates scans the string escapes and fails on a \uD800-\uDFFF escape
// that is not half of a high-then-low pair; Go would decode it as U+FFFD. A
// backslash only starts an escape, so \\ is skipped as one unit.
func checkSurrogates(b []byte) error {
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' {
			continue
		}
		i++
		if i >= len(b) || b[i] != 'u' {
			continue // an escaped backslash, quote or letter
		}
		n, ok := hex4(b, i+1)
		if !ok {
			continue // malformed: the JSON decoder reports it
		}
		i += 4
		switch {
		case n >= 0xD800 && n <= 0xDBFF:
			if i+6 < len(b) && b[i+1] == '\\' && b[i+2] == 'u' {
				if lo, ok := hex4(b, i+3); ok && lo >= 0xDC00 && lo <= 0xDFFF {
					i += 6
					continue
				}
			}
			return fmt.Errorf("a string holds an invalid surrogate escape")
		case n >= 0xDC00 && n <= 0xDFFF:
			return fmt.Errorf("a string holds an invalid surrogate escape")
		}
	}
	return nil
}

// scanDup walks one value and fails on a duplicate object key.
func scanDup(dec *json.Decoder) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	if d == '[' {
		for dec.More() {
			if err := scanDup(dec); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	}
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		k := kt.(string) // a key is always a string
		if seen[k] {
			return fmt.Errorf("duplicate key %q", k)
		}
		seen[k] = true
		if err := scanDup(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

// walk descends through nested objects; create adds missing ones.
func walk(root map[string]any, path []string, create bool) (map[string]any, bool) {
	cur := root
	for _, k := range path {
		v, has := cur[k]
		if !has {
			if !create {
				return nil, false
			}
			n := map[string]any{}
			cur[k] = n
			cur = n
			continue
		}
		n, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		cur = n
	}
	return cur, true
}

type mergeResult struct {
	data     []byte
	rec      mergeRec
	changed  bool // the file bytes change
	added    bool // the plan added an entry to the file
	dropped  bool // an entry the role recorded earlier is no longer planned
	conflict string
}

func keyStr(k []string) string { return strings.Join(k, "\x00") }

// applyMerge makes the settings bytes in cur hold the plan's entries. An entry
// is recorded when this run added it, or when it is already present and some
// role recorded it; a user's own entry is never recorded. An entry this role
// recorded earlier and no longer plans is removed, unless another role also
// recorded it.
func applyMerge(cur fstate, m plan.JSONMerge, rel string, own *mergeRec, others []*mergeRec) mergeResult {
	root := map[string]any{}
	if cur.exists {
		var err error
		if root, err = decodeObject(cur.data); err != nil {
			return mergeResult{conflict: "settings file is not usable: " + err.Error()}
		}
	}
	rec := mergeRec{Path: rel, Created: !cur.exists}
	var kept []mentry
	if own != nil {
		rec.Created = own.Created || !cur.exists
		kept = slices.Clone(own.Entries)
	}
	// Treat raw JSON strings in older manifests exactly like string Set entries.
	for i := range kept {
		kept[i] = kept[i].asStringSet()
	}
	m.Set = slices.Clone(m.Set)
	for i, e := range m.Set {
		if e.Raw != nil && e.Value == "" {
			entry := (mentry{Kind: "raw", Raw: e.Raw}).asStringSet()
			if entry.Kind == "set" {
				m.Set[i].Value = entry.Value
				m.Set[i].Raw = nil
			}
		}
	}
	if bad := overlappingWrites(m, own, others); bad != "" {
		return mergeResult{conflict: bad}
	}
	otherIDs := map[string]bool{}
	for _, o := range others {
		for _, e := range o.Entries {
			otherIDs[e.id()] = true
		}
	}
	planned := map[string]bool{}
	plannedSet := map[string]bool{}
	for _, e := range m.Append {
		planned[mentry{Kind: "append", Key: e.Key, Value: e.Value}.id()] = true
	}
	for _, e := range m.Set {
		plannedSet[setKind(e)+keyStr(e.Key)] = true
	}
	var gone []mentry
	kept = slices.DeleteFunc(kept, func(k mentry) bool {
		if planned[k.id()] || ((k.Kind == "set" || k.Kind == "raw") && plannedSet[k.Kind+keyStr(k.Key)]) {
			return false
		}
		if !otherIDs[k.id()] {
			gone = append(gone, k)
		}
		return true
	})
	dropped := len(kept) != len(own.entriesOrNil())
	removed := removeEntries(root, gone, nil)
	ownIDs := map[string]bool{}
	for _, e := range kept {
		ownIDs[e.id()] = true
	}
	added := false
	record := func(e mentry) {
		if !ownIDs[e.id()] {
			ownIDs[e.id()] = true
			kept = append(kept, e)
		}
	}
	for _, e := range m.Append {
		if e.Raw != nil {
			return mergeResult{conflict: fmt.Sprintf("%s is an append and cannot hold a raw value", strings.Join(e.Key, "."))}
		}
		parent, leaf, bad := locate(root, e.Key, true)
		if bad != "" {
			return mergeResult{conflict: bad}
		}
		me := mentry{Kind: "append", Key: e.Key, Value: e.Value}
		v, has := parent[leaf]
		arr, isArr := v.([]any)
		if has && !isArr {
			return mergeResult{conflict: fmt.Sprintf("%s is not an array", strings.Join(e.Key, "."))}
		}
		if slices.Contains(arr, any(e.Value)) {
			if ownIDs[me.id()] || otherIDs[me.id()] {
				record(me)
			}
			continue
		}
		parent[leaf] = append(arr, e.Value)
		if arr == nil {
			parent[leaf] = []any{e.Value}
		}
		added = true
		record(me)
	}
	for _, e := range m.Set {
		if e.Raw != nil {
			if e.Value != "" {
				return mergeResult{conflict: fmt.Sprintf("%s has both a value and a raw value", strings.Join(e.Key, "."))}
			}
			bad, ch := applyRaw(root, e, otherIDs, &kept, ownIDs, record)
			if bad != "" {
				return mergeResult{conflict: bad}
			}
			added = added || ch
			continue
		}
		parent, leaf, bad := locate(root, e.Key, true)
		if bad != "" {
			return mergeResult{conflict: bad}
		}
		me := mentry{Kind: "set", Key: e.Key, Value: e.Value}
		v, has := parent[leaf]
		if !has {
			parent[leaf] = e.Value
			added = true
			record(me)
			continue
		}
		s, isStr := v.(string)
		switch {
		case isStr && s == e.Value:
			if ownIDs[me.id()] || otherIDs[me.id()] {
				record(me)
			}
		case isStr && replaceable(kept, otherIDs, e.Key, s):
			parent[leaf] = e.Value
			added = true
			kept = slices.DeleteFunc(kept, func(k mentry) bool {
				return k.Kind == "set" && slices.Equal(k.Key, e.Key)
			})
			delete(ownIDs, mentry{Kind: "set", Key: e.Key, Value: s}.id())
			record(me)
		default:
			return mergeResult{conflict: fmt.Sprintf("%s is already set to a different value", strings.Join(e.Key, "."))}
		}
	}
	rec.Entries = kept
	res := mergeResult{rec: rec, changed: added || removed, added: added, dropped: dropped}
	if res.changed {
		res.data = encodeJSON(root)
	}
	return res
}

// Reject whole-object ownership and ownership below it before applying any edits.
func overlappingWrites(m plan.JSONMerge, own *mergeRec, others []*mergeRec) string {
	var planned, recorded []mentry
	for _, e := range m.Set {
		planned = append(planned, mentry{Key: e.Key, Raw: e.Raw})
	}
	for _, e := range m.Append {
		planned = append(planned, mentry{Key: e.Key})
	}
	recorded = append(recorded, own.entriesOrNil()...)
	for _, r := range others {
		recorded = append(recorded, r.Entries...)
	}
	ancestor := func(a, b mentry) bool {
		raw := bytes.TrimSpace(a.Raw)
		return len(raw) > 0 && raw[0] == '{' && len(a.Key) < len(b.Key) && slices.Equal(a.Key, b.Key[:len(a.Key)])
	}
	for _, e := range planned {
		for _, old := range recorded {
			if ancestor(e, old) || ancestor(old, e) {
				return fmt.Sprintf("overlapping settings keys %q and %q", e.Key, old.Key)
			}
		}
		recorded = append(recorded, e)
	}
	return ""
}

func setKind(e plan.Entry) string {
	if e.Raw != nil {
		return "raw"
	}
	return "set"
}

// applyRaw sets one raw entry. An equal value already there is adopted and
// left unrecorded unless some role recorded it; a different value is replaced
// only when this role alone wrote it, and is a conflict otherwise.
func applyRaw(root map[string]any, e plan.Entry, otherIDs map[string]bool, kept *[]mentry, ownIDs map[string]bool, record func(mentry)) (string, bool) {
	want, canon, err := parseRaw(e.Raw)
	if err != nil {
		return fmt.Sprintf("%s: raw value is not usable: %v", strings.Join(e.Key, "."), err), false
	}
	parent, leaf, bad := locate(root, e.Key, true)
	if bad != "" {
		return bad, false
	}
	me := mentry{Kind: "raw", Key: e.Key, Raw: canon}
	v, has := parent[leaf]
	switch {
	case !has:
		parent[leaf] = want
		record(me)
		return "", true
	case valEq(v, want):
		if ownIDs[me.id()] || otherIDs[me.id()] {
			record(me)
		}
		return "", false
	}
	oldIdx := slices.IndexFunc(*kept, func(k mentry) bool {
		return k.Kind == "raw" && slices.Equal(k.Key, e.Key) && rawIs(k.Raw, v) && !otherIDs[k.id()]
	})
	if oldIdx < 0 {
		return fmt.Sprintf("%s is already set to a different value", strings.Join(e.Key, ".")), false
	}
	delete(ownIDs, (*kept)[oldIdx].id())
	*kept = slices.Delete(*kept, oldIdx, oldIdx+1)
	parent[leaf] = want
	record(me)
	return "", true
}

func (r *mergeRec) entriesOrNil() []mentry {
	if r == nil {
		return nil
	}
	return r.Entries
}

// replaceable reports whether the value at key is one this role set alone.
func replaceable(kept []mentry, otherIDs map[string]bool, key []string, cur string) bool {
	id := mentry{Kind: "set", Key: key, Value: cur}.id()
	return slices.ContainsFunc(kept, func(k mentry) bool { return k.id() == id }) && !otherIDs[id]
}

// locate returns the object holding the key's last element.
func locate(root map[string]any, key []string, create bool) (map[string]any, string, string) {
	if len(key) == 0 {
		return nil, "", "an entry has an empty key"
	}
	parent, ok := walk(root, key[:len(key)-1], create)
	if !ok {
		return nil, "", fmt.Sprintf("%s crosses a value that is not an object", strings.Join(key, "."))
	}
	return parent, key[len(key)-1], ""
}

func isEmptyContainer(v any) bool {
	switch t := v.(type) {
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
}

func onlyEmpty(v any) bool {
	switch t := v.(type) {
	case []any:
		return len(t) == 0
	case map[string]any:
		for _, c := range t {
			if !onlyEmpty(c) {
				return false
			}
		}
		return true
	}
	return false
}

func prune(root map[string]any, path []string) {
	for i := len(path); i > 0; i-- {
		parent, ok := walk(root, path[:i-1], false)
		if !ok || !isEmptyContainer(parent[path[i-1]]) {
			return
		}
		delete(parent, path[i-1])
	}
}

type unmergeResult struct {
	data     []byte
	changed  bool
	del      bool
	conflict string
}

// removeEntries takes the entries out of root, except those in keep, and
// reports whether root changed. A value the user changed since is left alone.
func removeEntries(root map[string]any, entries []mentry, keep map[string]bool) bool {
	changed := false
	for _, e := range entries {
		if keep[e.id()] {
			continue
		}
		parent, leaf, bad := locate(root, e.Key, false)
		if bad != "" || parent == nil {
			continue // already gone
		}
		v, has := parent[leaf]
		if !has {
			continue
		}
		switch e.Kind {
		case "append":
			arr, ok := v.([]any)
			if !ok {
				continue
			}
			i := slices.Index(arr, any(e.Value))
			if i < 0 {
				continue
			}
			arr = slices.Delete(arr, i, i+1)
			parent[leaf] = arr
			changed = true
			if len(arr) == 0 {
				prune(root, e.Key)
			}
		case "raw":
			if !rawIs(e.Raw, v) {
				continue // the user changed it since; leave it
			}
			delete(parent, leaf)
			changed = true
			prune(root, e.Key[:len(e.Key)-1])
		case "set":
			if s, ok := v.(string); !ok || s != e.Value {
				continue // the user changed it since; leave it
			}
			delete(parent, leaf)
			changed = true
			prune(root, e.Key[:len(e.Key)-1])
		}
	}
	return changed
}

// removeMerge takes out the entries rec recorded, except those another role
// also recorded (keep). createdAny allows deleting a file that ends up empty.
func removeMerge(cur fstate, rec *mergeRec, keep map[string]bool, createdAny bool) unmergeResult {
	root, err := decodeObject(cur.data)
	if err != nil {
		return unmergeResult{conflict: "settings file is not usable: " + err.Error()}
	}
	changed := removeEntries(root, rec.Entries, keep)
	res := unmergeResult{changed: changed}
	if createdAny && onlyEmpty(root) {
		res.del = true
		return res
	}
	if changed {
		res.data = encodeJSON(root)
	}
	return res
}
