package bleveindex

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"sort"
	"strconv"

	bleve "github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search/query"

	"github.com/dengzii/hound/internal/domain"
)

func metadataFilterTokens(metadata map[string]any) []string {
	result := make([]string, 0, len(metadata))
	appendMetadataTokens(&result, nil, metadata)
	sort.Strings(result)
	return result
}

func appendMetadataTokens(result *[]string, path []string, metadata map[string]any) {
	keys := make([]string, 0, len(metadata))
	for key := range metadata {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		currentPath := append(append([]string(nil), path...), key)
		value := metadata[key]
		if nested, ok := filterMap(value); ok {
			appendMetadataTokens(result, currentPath, nested)
			continue
		}
		if values, ok := filterSlice(value); ok {
			for _, item := range values {
				if token, err := filterToken(currentPath, item); err == nil {
					*result = append(*result, token)
				}
			}
			continue
		}
		if token, err := filterToken(currentPath, value); err == nil {
			*result = append(*result, token)
		}
	}
}

func metadataFilterQuery(filter domain.Filter) (query.Query, bool, error) {
	if len(filter) == 0 {
		return nil, false, nil
	}
	must := make([]query.Query, 0, len(filter))
	requiresFullScan := false
	if err := appendFilterQueries(&must, &requiresFullScan, nil, map[string]any(filter)); err != nil {
		return nil, false, err
	}
	if len(must) == 0 {
		return nil, requiresFullScan, nil
	}
	if len(must) == 1 {
		return must[0], requiresFullScan, nil
	}
	combined := bleve.NewBooleanQuery()
	combined.AddMust(must...)
	return combined, requiresFullScan, nil
}

func appendFilterQueries(result *[]query.Query, requiresFullScan *bool, path []string, filter map[string]any) error {
	keys := make([]string, 0, len(filter))
	for key := range filter {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if key == "" {
			return fmt.Errorf("bleve lexical filter keys cannot be empty")
		}
		currentPath := append(append([]string(nil), path...), key)
		value := filter[key]
		if nested, ok := filterMap(value); ok {
			if err := appendFilterQueries(result, requiresFullScan, currentPath, nested); err != nil {
				return err
			}
			continue
		}
		if value == nil {
			// Nil matches both an explicit null and an absent field, so it is
			// verified after scoring instead of being reduced to a term query.
			*requiresFullScan = true
			continue
		}
		if values, ok := filterSlice(value); ok {
			if len(values) == 0 {
				return fmt.Errorf("bleve lexical filter %q cannot use an empty list", key)
			}
			disjuncts := make([]query.Query, 0, len(values))
			for _, item := range values {
				termQuery, err := tokenQuery(currentPath, item)
				if err != nil {
					return fmt.Errorf("bleve lexical filter %q contains an unsupported list value", key)
				}
				disjuncts = append(disjuncts, termQuery)
			}
			if len(disjuncts) == 1 {
				*result = append(*result, disjuncts[0])
			} else {
				*result = append(*result, bleve.NewDisjunctionQuery(disjuncts...))
			}
			continue
		}
		termQuery, err := tokenQuery(currentPath, value)
		if err != nil {
			return fmt.Errorf("bleve lexical filter %q has unsupported value type %T", key, value)
		}
		*result = append(*result, termQuery)
	}
	return nil
}

func tokenQuery(path []string, value any) (query.Query, error) {
	token, err := filterToken(path, value)
	if err != nil {
		return nil, err
	}
	termQuery := bleve.NewTermQuery(token)
	termQuery.SetField(filterTokensField)
	return termQuery, nil
}

func filterToken(path []string, value any) (string, error) {
	canonical, err := canonicalFilterScalar(value)
	if err != nil {
		return "", err
	}
	encodedPath, err := json.Marshal(path)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(append(append(encodedPath, 0), canonical...))
	return hex.EncodeToString(hash[:]), nil
}

func canonicalFilterScalar(value any) ([]byte, error) {
	if value == nil {
		return []byte("null"), nil
	}
	if number, ok := numericString(value); ok {
		rational, valid := new(big.Rat).SetString(number)
		if !valid {
			return nil, fmt.Errorf("invalid number")
		}
		return []byte("number:" + rational.RatString()), nil
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.String:
		return []byte("string:" + reflected.String()), nil
	case reflect.Bool:
		return []byte("bool:" + strconv.FormatBool(reflected.Bool())), nil
	default:
		return nil, fmt.Errorf("unsupported scalar %T", value)
	}
}

func metadataMatchesFilter(metadata map[string]any, filter domain.Filter) bool {
	for key, expected := range filter {
		actual, exists := metadata[key]
		if nested, ok := filterMap(expected); ok {
			if len(nested) == 0 {
				continue
			}
			actualMap, valid := filterMap(actual)
			if !exists || !valid || !metadataMatchesFilter(actualMap, domain.Filter(nested)) {
				return false
			}
			continue
		}
		if expected == nil {
			if exists && actual != nil {
				return false
			}
			continue
		}
		expectedValues, isSlice := filterSlice(expected)
		if !isSlice {
			expectedValues = []any{expected}
		}
		if !anyScalarMatches(actual, expectedValues) {
			return false
		}
	}
	return true
}

func anyScalarMatches(actual any, expected []any) bool {
	actualValues, isSlice := filterSlice(actual)
	if !isSlice {
		actualValues = []any{actual}
	}
	for _, actualValue := range actualValues {
		for _, expectedValue := range expected {
			left, leftErr := canonicalFilterScalar(actualValue)
			right, rightErr := canonicalFilterScalar(expectedValue)
			if leftErr == nil && rightErr == nil && string(left) == string(right) {
				return true
			}
		}
	}
	return false
}

func numericString(value any) (string, bool) {
	if number, ok := value.(json.Number); ok {
		return number.String(), true
	}
	if value == nil {
		return "", false
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(reflected.Int(), 10), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(reflected.Uint(), 10), true
	case reflect.Float32, reflect.Float64:
		value := reflected.Float()
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return "", false
		}
		return strconv.FormatFloat(value, 'g', -1, reflected.Type().Bits()), true
	default:
		return "", false
	}
}

func filterMap(value any) (map[string]any, bool) {
	switch typed := value.(type) {
	case map[string]any:
		return typed, true
	case domain.Filter:
		return map[string]any(typed), true
	default:
		return nil, false
	}
}

func filterSlice(value any) ([]any, bool) {
	if value == nil {
		return nil, false
	}
	reflected := reflect.ValueOf(value)
	if reflected.Kind() != reflect.Slice && reflected.Kind() != reflect.Array {
		return nil, false
	}
	values := make([]any, reflected.Len())
	for index := range values {
		values[index] = reflected.Index(index).Interface()
	}
	return values, true
}
