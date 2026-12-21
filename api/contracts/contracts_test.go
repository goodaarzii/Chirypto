package contracts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestJSONSchemaDocumentsAreValid(t *testing.T) {
	t.Parallel()

	paths := []string{
		filepath.Join("..", "events", "v1", "envelope.schema.json"),
		filepath.Join("..", "events", "v1", "market.quote.updated.v1.schema.json"),
		filepath.Join("..", "events", "v1", "app.alert_rule.upserted.v1.schema.json"),
		filepath.Join("..", "events", "v1", "app.alert_rule.deleted.v1.schema.json"),
		filepath.Join("..", "events", "v1", "alert.triggered.v1.schema.json"),
		filepath.Join("..", "events", "v1", "notification.delivery.updated.v1.schema.json"),
		filepath.Join("..", "websocket", "v1", "messages.schema.json"),
	}

	for _, path := range paths {
		t.Run(filepath.Base(filepath.Dir(path))+"/"+filepath.Base(path), func(t *testing.T) {
			t.Parallel()

			contents, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read schema %q: %v", path, err)
			}

			var schema map[string]json.RawMessage
			if err := json.Unmarshal(contents, &schema); err != nil {
				t.Fatalf("decode schema %q: %v", path, err)
			}

			if got := string(schema["$schema"]); got != `"https://json-schema.org/draft/2020-12/schema"` {
				t.Errorf("schema %q uses $schema %s, want JSON Schema 2020-12", path, got)
			}
			if _, ok := schema["$id"]; !ok {
				t.Errorf("schema %q has no $id", path)
			}
		})
	}
}
