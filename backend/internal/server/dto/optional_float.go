package dto

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"
)

// OptionalFloat preserves JSON field presence for patch-style request DTOs.
//
// Missing field: Set=false.
// Explicit null or empty string: Set=true, Null=true.
// Number: Set=true, Null=false, Value=<number>.
type OptionalFloat struct {
	Set   bool
	Null  bool
	Value float64
}

func NewOptionalFloat(value float64) OptionalFloat {
	return OptionalFloat{Set: true, Value: value}
}

func (o *OptionalFloat) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	switch dec.PeekKind() {
	case jsontext.KindNull, jsontext.KindString:
		token, err := dec.ReadToken()
		if err != nil {
			return err
		}
		if token.Kind() == jsontext.KindString && strings.TrimSpace(token.String()) != "" {
			return fmt.Errorf("must be a number or null")
		}
		*o = OptionalFloat{Set: true, Null: true}
	default:
		var value float64
		if err := json.UnmarshalDecode(dec, &value); err != nil {
			return err
		}
		*o = NewOptionalFloat(value)
	}
	return nil
}

func (o OptionalFloat) MarshalJSONTo(enc *jsontext.Encoder) error {
	if !o.Set || o.Null {
		return enc.WriteToken(jsontext.Null)
	}
	return json.MarshalEncode(enc, o.Value)
}

func (o OptionalFloat) Ptr() *float64 {
	if !o.Set || o.Null {
		return nil
	}
	value := o.Value
	return &value
}

func (o OptionalFloat) PtrOrDefault(defaultValue float64) *float64 {
	if !o.Set {
		return nil
	}
	if o.Null {
		value := defaultValue
		return &value
	}
	value := o.Value
	return &value
}
