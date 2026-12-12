package main

import (
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestPublicAPI(t *testing.T) {
	for _, test := range []struct {
		name, extra string
	}{
		{"global security", `"security":[{"auth":[]}]`},
		{"scheme", `"components":{"securitySchemes":{"auth":{"type":"http","scheme":"bearer"}}}`},
		{"operation security", `"paths":{"/eval/ticks":{"post":{"security":[{"auth":[]}]}}}`},
		{"unauthorized", `"paths":{"/eval/ticks":{"post":{"responses":{"401":{"description":"unauthorized"}}}}}`},
		{"header reference", `"components":{"parameters":{"Auth":{"name":"Authorization","in":"header","schema":{"type":"string"}}}},
			"paths":{"/eval/ticks":{"parameters":[{"$ref":"#/components/parameters/Auth"}],"post":{}}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			doc, err := openapi3.NewLoader().LoadFromData([]byte(`{` + test.extra + `}`))
			if err != nil {
				t.Fatal(err)
			}
			if publicAPI(doc) == nil {
				t.Fatal("expected public contract violation")
			}
		})
	}
}
