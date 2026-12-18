package vyosapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

const (
	// invalidKey is what VyOS 2026.11.26-0016-rolling answers a query with
	// a key it does not know, with HTTP status 200.
	invalidKey = "invalid API key"
	// unconfiguredSubsystem is the op-mode error of a service that is not
	// configured.
	unconfiguredSubsystem = "UnconfiguredSubsystem"
)

// QueryError is a query the router could not serve.
type QueryError struct {
	Query string
	// Name is the op-mode error, like "UnconfiguredSubsystem"; "" when the
	// router gave none.
	Name    string
	Message string
	// Unconfigured says that the service the query asks about is not
	// configured; it is read from the router's name before the key is
	// replaced in it.
	Unconfigured bool
}

func (e *QueryError) Error() string {
	if e.Name == "" {
		return fmt.Sprintf("query %s: %s", e.Query, e.Message)
	}
	return fmt.Sprintf("query %s: %s: %s", e.Query, e.Name, e.Message)
}

// Query runs the read-only GraphQL query name, with args as GraphQL
// arguments beside the key ("" for none, like "family: inet, state: stale"),
// and returns its result. name and args are the caller's own text: they go
// into the document as they are. A key the router refuses is an *Error
// with status 401, a router without GraphQL one with status 404.
func (c *Client) Query(ctx context.Context, name, args string) (json.RawMessage, error) {
	fields, err := c.query(ctx, []string{name}, args)
	if err != nil {
		return nil, fmt.Errorf("query %s: %w", name, err)
	}
	return c.result(name, fields[name])
}

// QueryGroup selects distinct fields taking only the API key. A failure
// of the optional field leaves it out of the result.
func (c *Client) QueryGroup(ctx context.Context, required []string, optional string) (map[string]json.RawMessage, error) {
	names := slices.Concat(required, []string{optional})
	fields, err := c.query(ctx, names, "")
	// Validation and serialization errors can cost the whole document.
	var refusal *Error
	retry := len(fields) == 0 && !Unreached(err)
	if errors.As(err, &refusal) {
		retry = refusal.Status == http.StatusBadRequest || refusal.Status == http.StatusInternalServerError
	}
	if retry && ctx.Err() == nil {
		fields, err = c.query(ctx, required, "")
	}
	if err != nil {
		return nil, fmt.Errorf("query %s: %w", strings.Join(names, ", "), err)
	}
	results := make(map[string]json.RawMessage, len(names))
	for _, name := range required {
		result, err := c.result(name, fields[name])
		if err != nil {
			return nil, err
		}
		results[name] = result
	}
	if result, err := c.result(optional, fields[optional]); err == nil {
		results[optional] = result
	}
	return results, nil
}

func (c *Client) query(ctx context.Context, names []string, args string) (map[string]*queryAnswer, error) {
	// A GraphQL string is written like a JSON string.
	key, err := json.Marshal(c.Key())
	if err != nil {
		return nil, err
	}
	arguments := "key: " + string(key)
	if args != "" {
		arguments += ", " + args
	}
	// A query operation: GraphQL runs no mutation inside it.
	var document strings.Builder
	document.WriteString("query { ")
	for _, name := range names {
		document.WriteString(name + "(data: {" + arguments + "}) { success errors op_mode_error { name message vyos_code } data { result } } ")
	}
	document.WriteString("}")
	body, err := json.Marshal(map[string]string{"query": document.String()})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/graphql", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.send(c.http, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var a struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
		Data map[string]*queryAnswer `json:"data"`
	}
	if resp.StatusCode != http.StatusOK {
		message := string(raw)
		if json.Unmarshal(raw, &a) == nil && len(a.Errors) > 0 {
			message = a.Errors[0].Message
		}
		e := c.refusal(resp.StatusCode, message)
		e.GraphQL = true
		return nil, e
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("answer is no JSON: %w", err)
	}
	return a.Data, nil
}

type queryAnswer struct {
	Success     bool     `json:"success"`
	Errors      []string `json:"errors"`
	OpModeError *struct {
		Name    string `json:"name"`
		Message string `json:"message"`
	} `json:"op_mode_error"`
	Data *struct {
		Result json.RawMessage `json:"result"`
	} `json:"data"`
}

func (c *Client) result(name string, answer *queryAnswer) (json.RawMessage, error) {
	switch {
	case answer == nil:
		return nil, fmt.Errorf("the answer holds no %s", name)
	case answer.Success && answer.Data != nil:
		return answer.Data.Result, nil
	case answer.OpModeError != nil:
		return nil, &QueryError{
			Query: name, Name: c.redact(answer.OpModeError.Name), Message: c.redact(answer.OpModeError.Message),
			Unconfigured: answer.OpModeError.Name == unconfiguredSubsystem,
		}
	case slices.Contains(answer.Errors, invalidKey):
		return nil, &Error{Status: http.StatusUnauthorized, Message: invalidKey, GraphQL: true}
	}
	return nil, &QueryError{Query: name, Message: c.redact(strings.Join(answer.Errors, "; "))}
}
