// Command contractcheck checks a local OpenAPI draft against the organizer's
// examples and public rule inputs. It does not run or contact an alert engine.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

const (
	rulesPath    = "/users/{user_id}/rules"
	rulePath     = rulesPath + "/{rule_id}"
	alertsPath   = "/users/{user_id}/alerts"
	backtestPath = rulePath + "/backtest"
	ticksPath    = "/eval/ticks"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: contractcheck <openapi.yaml> <organizer-evals-dir>")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "contractcheck:", err)
		os.Exit(1)
	}
}

func run(spec, evals string) error {
	// Keep external references disabled. Validate also checks inline and named
	// examples against their schemas, including referenced responses.
	doc, err := openapi3.NewLoader().LoadFromFile(spec)
	if err != nil {
		return fmt.Errorf("load %s: %w", spec, err)
	}
	if doc.OpenAPI != "3.0.3" {
		return fmt.Errorf("expected OpenAPI 3.0.3, got %q", doc.OpenAPI)
	}
	if err := doc.Validate(context.Background(), openapi3.EnableSchemaFormatValidation()); err != nil {
		return fmt.Errorf("validate %s: %w", spec, err)
	}
	if err := publicAPI(doc); err != nil {
		return err
	}

	var c checks
	c.routes(doc)
	if c.failed > 0 {
		return fmt.Errorf("invalid API routes")
	}
	if err := c.fixtures(filepath.Join(evals, "public_cases.json")); err != nil {
		return err
	}
	if err := c.readme(filepath.Join(evals, "..", "README.md")); err != nil {
		return err
	}
	c.conditions()
	c.envelopes()
	if c.failed != 0 {
		return fmt.Errorf("%d schema checks failed", c.failed)
	}
	fmt.Printf("OK: public OpenAPI %s, embedded examples, %d public cases, README and schema checks (static only)\n", doc.OpenAPI, c.cases)
	return nil
}

func publicAPI(doc *openapi3.T) error {
	if len(doc.Security) != 0 || len(doc.Components.SecuritySchemes) != 0 {
		return fmt.Errorf("public API must not declare global security or security schemes")
	}
	for path, item := range doc.Paths {
		for method, op := range item.Operations() {
			if op.Security != nil && len(*op.Security) != 0 || op.Responses["401"] != nil {
				return fmt.Errorf("%s %s must be public, without security requirements or 401", method, path)
			}
			for _, params := range []openapi3.Parameters{item.Parameters, op.Parameters} {
				for _, ref := range params {
					p := ref.Value
					switch p.In {
					case "path":
						if !p.Required || !strings.Contains(path, "{"+p.Name+"}") || p.Schema == nil || p.Schema.Value.Type != "string" {
							return fmt.Errorf("%s %s: expected required string path parameter %q", method, path, p.Name)
						}
					case "query":
						if !p.Required || method == "GET" && (path == alertsPath && p.Name == "since" || path == backtestPath && p.Name == "days") {
							continue
						}
						fallthrough
					default:
						return fmt.Errorf("%s %s: unexpected %s parameter %q", method, path, p.In, p.Name)
					}
				}
			}
		}
	}
	return nil
}

type checks struct {
	create, ticks, created, accepted, list, alerts, backtest, days *openapi3.Schema
	errors                                                         map[string]*openapi3.Schema
	cases, failed                                                  int
}

func (c *checks) fail(label string, reason any) {
	c.failed++
	fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", label, reason)
}

func (c *checks) shape(schema *openapi3.Schema, label string, value any, valid bool) {
	if schema == nil {
		c.fail(label, "missing schema")
		return
	}
	err := schema.VisitJSON(value, openapi3.EnableFormatValidation())
	if valid && err != nil {
		c.fail(label, err)
	} else if !valid && err == nil {
		c.fail(label, "unexpectedly accepted")
	}
}

func (c *checks) routes(doc *openapi3.T) {
	c.errors = make(map[string]*openapi3.Schema)
	schema := func(content openapi3.Content, label string) *openapi3.Schema {
		if media := content["application/json"]; media != nil && media.Schema != nil {
			return media.Schema.Value
		}
		c.fail(label, "missing application/json schema")
		return nil
	}
	operation := func(method, path string) *openapi3.Operation {
		if item := doc.Paths[path]; item != nil {
			if op := item.GetOperation(method); op != nil {
				if bad := op.Responses["400"]; bad != nil {
					c.errors[method+" "+path] = schema(bad.Value.Content, method+" "+path+" 400")
				} else if method == "POST" {
					c.fail(method+" "+path, "missing 400")
				}
				return op
			}
		}
		c.fail(method+" "+path, "missing operation")
		return &openapi3.Operation{}
	}
	post := func(path, status string) (*openapi3.Schema, *openapi3.Schema) {
		op := operation("POST", path)
		var request, response *openapi3.Schema
		if op.RequestBody == nil || !op.RequestBody.Value.Required {
			c.fail("POST "+path, "expected required request body")
		} else {
			request = schema(op.RequestBody.Value.Content, "POST "+path)
		}
		if result := op.Responses[status]; result != nil {
			response = schema(result.Value.Content, "POST "+path+" "+status)
		} else {
			c.fail("POST "+path, "missing "+status)
		}
		return request, response
	}
	get := func(path string) *openapi3.Schema {
		if result := operation("GET", path).Responses["200"]; result != nil {
			return schema(result.Value.Content, "GET "+path+" 200")
		}
		c.fail("GET "+path, "missing 200")
		return nil
	}
	query := func(path, name string) *openapi3.Schema {
		if item := doc.Paths[path]; item != nil && item.Get != nil {
			p := item.Get.Parameters.GetByInAndName("query", name)
			if p == nil {
				p = item.Parameters.GetByInAndName("query", name)
			}
			if p != nil && p.Schema != nil {
				return p.Schema.Value
			}
		}
		c.fail("GET "+path, "missing query parameter "+name)
		return nil
	}
	c.create, c.created = post(rulesPath, "201")
	c.ticks, c.accepted = post(ticksPath, "200")
	c.list, c.alerts, c.backtest = get(rulesPath), get(alertsPath), get(backtestPath)
	since := query(alertsPath, "since")
	c.shape(since, "since with milliseconds", "2026-12-12T15:00:00.480Z", true)
	c.shape(since, "date-only since", "2026-12-12", false)
	c.days = query(backtestPath, "days")
	c.shape(c.days, "fractional days", 3.5, false)
	c.shape(c.days, "nonpositive days", 0.0, false)
	c.shape(c.days, "maximum days", 4996.0, true)
	c.shape(c.days, "excessive days", 4997.0, false)
	for code := range operation("DELETE", rulePath).Responses {
		if strings.HasPrefix(code, "2") && len(code) == 3 {
			return
		}
	}
	c.fail("DELETE "+rulePath, "expected 2xx response")
}
