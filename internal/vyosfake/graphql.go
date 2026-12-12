package vyosfake

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Each field has the key first, then the arguments.
var queryField = regexp.MustCompile(`^(\w+)\(data: \{key: ("(?:[^"\\]|\\.)*")(?:, ([^}]*))?\}\) \{ success errors op_mode_error \{ name message vyos_code \} data \{ result \} \} `)

// opModeCodes are the codes VyOS 2026.11.26-0016-rolling gives its op-mode
// errors.
var opModeCodes = map[string]int{"UnconfiguredSubsystem": 2000, "DataUnavailable": 2001}

// queryAnswer is what the router answers a query: a result, an op-mode
// error, or an HTTP status with a text when it fails to answer at all.
type queryAnswer struct {
	result        json.RawMessage
	name, message string
	status        int
}

// awaitLimit bounds AwaitAsked; it delays only a test that fails.
const awaitLimit = 30 * time.Second

func queryKey(name, args string) string { return name + "(" + args + ")" }

// SetGraphQL enables or disables the GraphQL API; a new router has it
// enabled.
func (r *Router) SetGraphQL(enabled bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.graphQL = enabled
}

// SetQuery makes the query name with the arguments args answer the result,
// a JSON value. A query never set is one the router does not have.
func (r *Router) SetQuery(name, args, result string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries[queryKey(name, args)] = queryAnswer{result: json.RawMessage(result)}
}

// SetResults replaces a group of key-only answers between requests.
func (r *Router) SetResults(results map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name, value := range results {
		raw, err := json.Marshal(value)
		if err != nil {
			r.t.Fatalf("%s result: %v", name, err)
		}
		r.queries[queryKey(name, "")] = queryAnswer{result: raw}
	}
}

// SetQueryError makes the query fail with the op-mode error opModeName.
func (r *Router) SetQueryError(name, args, opModeName, message string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries[queryKey(name, args)] = queryAnswer{name: opModeName, message: message}
}

// SetQueryStatus makes the query fail with an HTTP status and a text, as
// VyOS 2026.11.26-0016-rolling answers a query whose result it cannot
// write.
func (r *Router) SetQueryStatus(name, args string, status int, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queries[queryKey(name, args)] = queryAnswer{status: status, message: text}
}

// Queries counts GraphQL requests, not individual fields.
func (r *Router) Queries() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.queried
}

// Asked returns how often the query name with the arguments args was sent,
// with GraphQL enabled or not.
func (r *Router) Asked(name, args string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.asked[queryKey(name, args)]
}

// AwaitAsked waits until the query name with the arguments args has been
// sent count times, and fails the test after awaitLimit.
func (r *Router) AwaitAsked(name, args string, count int) {
	r.t.Helper()
	timeout := time.After(awaitLimit)
	for {
		r.mu.Lock()
		asked, sent := r.asked[queryKey(name, args)], r.sent
		r.mu.Unlock()
		if asked >= count {
			return
		}
		select {
		case <-sent:
		case <-timeout:
			r.t.Fatalf("%s was sent %d times in %v, want %d", queryKey(name, args), asked, awaitLimit, count)
		}
	}
}

// graphql answers /graphql as VyOS 2026.11.26-0016-rolling does. Anything
// but a query operation fails the test.
func (r *Router) graphql(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Query string `json:"query"`
	}
	raw, err := io.ReadAll(req.Body)
	if err == nil {
		err = json.Unmarshal(raw, &body)
	}
	if err != nil {
		graphqlError(w, "the body is no JSON object with a query")
		return
	}
	if strings.Contains(body.Query, "mutation") {
		r.t.Errorf("the router was sent a mutation: %s", body.Query)
		graphqlError(w, "the fake takes no mutation")
		return
	}
	rest, ok := strings.CutPrefix(body.Query, "query { ")
	var fields [][]string
	for ok && rest != "}" {
		m := queryField.FindStringSubmatch(rest)
		if m == nil {
			break
		}
		fields = append(fields, m)
		r.asked[queryKey(m[1], m[3])]++
		rest = rest[len(m[0]):]
	}
	if len(fields) == 0 || rest != "}" {
		r.t.Errorf("the router was sent a document that is not the gateway's query: %s", body.Query)
		graphqlError(w, "Syntax Error")
		return
	}
	close(r.sent)
	r.sent = make(chan struct{})
	if !r.graphQL {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not Found"})
		return
	}
	r.queried++
	data := map[string]any{}
	for _, m := range fields {
		result := r.answerField(w, m[1], m[2], m[3])
		if result == nil {
			return
		}
		data[m[1]] = result
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data})
}

func (r *Router) answerField(w http.ResponseWriter, name, quotedKey, args string) map[string]any {
	var key string
	if err := json.Unmarshal([]byte(quotedKey), &key); err != nil {
		graphqlError(w, "Syntax Error")
		return nil
	}
	if r.OnQuery != nil {
		r.mu.Unlock()
		r.OnQuery(name, args)
		r.mu.Lock()
	}
	answer, known := r.queries[queryKey(name, args)]
	result := map[string]any{"success": false, "errors": nil, "op_mode_error": nil, "data": nil}
	switch {
	case !known:
		graphqlError(w, "Cannot query field '"+name+"' on type 'Query'.")
		return nil
	case key != r.Key:
		result["errors"] = []string{"invalid API key"}
	case answer.status != 0:
		http.Error(w, answer.message, answer.status)
		return nil
	case answer.name != "":
		result["errors"] = []string{"op_mode_error"}
		result["op_mode_error"] = map[string]any{"name": answer.name, "message": answer.message, "vyos_code": opModeCodes[answer.name]}
	default:
		result["success"] = true
		result["data"] = map[string]any{"result": answer.result}
	}
	return result
}

func graphqlError(w http.ResponseWriter, message string) {
	writeJSON(w, http.StatusBadRequest, map[string]any{"errors": []any{map[string]any{"message": message}}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
