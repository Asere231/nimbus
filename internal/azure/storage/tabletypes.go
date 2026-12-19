package storage

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"
	"time"
)

// A property's type. JSON has no Int64, DateTime, Guid or Binary, so those
// travel as text with a `name@odata.type` beside them. Dropping that
// annotation, as Nimbus did until 2026-12-19, hands every one of them back as
// a string: the SDK returned '1099511627777' for an Int64 it had written.
const (
	edmBinary   = "Edm.Binary"
	edmBoolean  = "Edm.Boolean"
	edmDateTime = "Edm.DateTime"
	edmDouble   = "Edm.Double"
	edmGUID     = "Edm.Guid"
	edmInt32    = "Edm.Int32"
	edmInt64    = "Edm.Int64"
	edmString   = "Edm.String"
)

const odataTypeSuffix = "@odata.type"

// decodeEntity reads an entity off the wire. Numbers are kept as they were
// written (json.Number), so a whole double stays `2.0` and an integer past
// 2^53 keeps its last digit.
func decodeEntity(body io.Reader) (*Entity, error) {
	dec := json.NewDecoder(io.LimitReader(body, 4<<20))
	dec.UseNumber()
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		return nil, errInvalidEntity
	}
	e := &Entity{Properties: map[string]any{}}
	_, hasPK := raw["PartitionKey"].(string)
	_, hasRK := raw["RowKey"].(string)
	for k, v := range raw {
		switch {
		case k == "PartitionKey":
			e.PartitionKey, _ = v.(string)
		case k == "RowKey":
			e.RowKey, _ = v.(string)
		case k == "Timestamp", strings.HasPrefix(k, "odata."), strings.HasSuffix(k, odataTypeSuffix):
			// The service owns Timestamp: "the value will be ignored".
		default:
			edm, _ := raw[k+odataTypeSuffix].(string)
			value, keep, err := typedProperty(edm, v)
			if err != nil {
				return nil, &entityError{fmt.Sprintf("The property %s is not valid: %v.", k, err)}
			}
			e.Properties[k] = value
			if keep != "" {
				if e.Types == nil {
					e.Types = map[string]string{}
				}
				e.Types[k] = keep
			}
		}
	}
	if !hasPK && !hasRK {
		return nil, errInvalidEntity
	}
	return e, nil
}

// typedProperty checks a value against its declared type and returns it in the
// form it is stored, with the type to keep -- empty when JSON says it already.
func typedProperty(edm string, v any) (any, string, error) {
	s, isText := v.(string)
	if n, ok := v.(json.Number); ok {
		s = n.String()
	}
	bad := fmt.Errorf("%v is not an %s", v, edm)
	switch edm {
	case "", edmString, edmBoolean, edmInt32:
		return v, "", nil
	case edmInt64:
		// Azure answers an Int64 as text whichever way it was sent.
		if i, ok := new(big.Int).SetString(s, 10); v != nil && (!ok || !i.IsInt64()) {
			return nil, "", bad
		}
	case edmDouble:
		if isText {
			if _, err := strconv.ParseFloat(s, 64); err != nil {
				return nil, "", bad
			}
			break
		}
		if n, ok := v.(json.Number); ok && !strings.ContainsAny(s, ".eE") {
			return n + ".0", "", nil
		}
		return v, "", nil
	case edmDateTime:
		if _, ok := parseTableTime(s); v != nil && !ok {
			return nil, "", bad
		}
	case edmGUID:
		if v != nil && !guidShape.MatchString(s) {
			return nil, "", bad
		}
	case edmBinary:
		if _, err := base64.StdEncoding.DecodeString(s); err != nil {
			return nil, "", bad
		}
	default:
		return nil, "", fmt.Errorf("%s is not a type the Table service has", edm)
	}
	if v == nil {
		return nil, edm, nil
	}
	return s, edm, nil
}

// UnmarshalJSON loads a saved entity with its numbers as they were written. A
// file from before types were kept has none, and loads as it did.
func (e *Entity) UnmarshalJSON(raw []byte) error {
	type plain Entity
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	return dec.Decode((*plain)(e))
}

// entityJSON writes an entity at a metadata level, holding only the selected
// properties when there is a selection. With no metadata the types are left
// out: that client asked not to be told.
func entityJSON(e *Entity, metadata string, sel []string) map[string]any {
	all := map[string]any{
		"PartitionKey": e.PartitionKey,
		"RowKey":       e.RowKey,
		"Timestamp":    e.Timestamp.Format(time.RFC3339Nano),
	}
	for k, v := range e.Properties {
		all[k] = v
	}
	out := all
	if sel != nil {
		out = map[string]any{}
		for _, k := range sel {
			out[k] = all[k] // null for one the entity lacks, as documented
		}
	}
	if metadata != "nometadata" {
		for k, edm := range e.Types {
			if _, there := out[k]; there {
				out[k+odataTypeSuffix] = edm
			}
		}
		out["odata.etag"] = e.ETag
	}
	return out
}

// metadataLevel reads the OData level out of an Accept header.
func metadataLevel(accept string) string {
	for _, level := range []string{"nometadata", "fullmetadata"} {
		if strings.Contains(accept, "odata="+level) {
			return level
		}
	}
	return "minimalmetadata"
}
