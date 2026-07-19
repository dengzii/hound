package qdrant

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/dengzii/hound/internal/domain"
)

func buildMetadataFilter(filter domain.Filter) (map[string]any, error) {
	if len(filter) == 0 {
		return nil, nil
	}
	conditions := make([]map[string]any, 0, len(filter))
	if err := appendFilterMap(&conditions, "metadata", map[string]any(filter)); err != nil {
		return nil, err
	}
	return map[string]any{"must": conditions}, nil
}

func appendFilterMap(conditions *[]map[string]any, prefix string, values map[string]any) error {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("qdrant filter keys cannot be empty")
		}
		path := prefix + "." + key
		value := values[key]
		switch nested := value.(type) {
		case map[string]any:
			if err := appendFilterMap(conditions, path, nested); err != nil {
				return err
			}
		case domain.Filter:
			if err := appendFilterMap(conditions, path, map[string]any(nested)); err != nil {
				return err
			}
		default:
			condition, err := filterCondition(path, value)
			if err != nil {
				return err
			}
			*conditions = append(*conditions, condition)
		}
	}
	return nil
}

func filterCondition(key string, value any) (map[string]any, error) {
	if value == nil {
		return map[string]any{"is_null": map[string]any{"key": key}}, nil
	}
	valueType := reflect.TypeOf(value)
	if valueType.Kind() == reflect.Slice || valueType.Kind() == reflect.Array {
		valueValue := reflect.ValueOf(value)
		if valueValue.Len() == 0 {
			return nil, fmt.Errorf("qdrant filter %q cannot use an empty list", key)
		}
		items := make([]any, 0, valueValue.Len())
		for index := 0; index < valueValue.Len(); index++ {
			item := valueValue.Index(index).Interface()
			if !isFilterScalar(item) {
				return nil, fmt.Errorf("qdrant filter %q contains an unsupported list value", key)
			}
			items = append(items, item)
		}
		return map[string]any{"key": key, "match": map[string]any{"any": items}}, nil
	}
	if !isFilterScalar(value) {
		return nil, fmt.Errorf("qdrant filter %q has unsupported value type %T", key, value)
	}
	return map[string]any{"key": key, "match": map[string]any{"value": value}}, nil
}

func isFilterScalar(value any) bool {
	if _, ok := value.(json.Number); ok {
		return true
	}
	valueType := reflect.TypeOf(value)
	if valueType == nil {
		return false
	}
	switch valueType.Kind() {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	default:
		return false
	}
}
