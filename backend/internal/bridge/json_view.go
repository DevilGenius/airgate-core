package bridge

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
)

// DecodeFields validates the complete request with the normal JSON rules but
// borrows field bytes from the request. Replace map entries on rewrite; never
// edit a field's contents in place. Views cannot outlive this request.
func DecodeFields(body []byte) (map[string]jsontext.Value, error) {
	var fields map[string]jsontext.Value
	err := unmarshalView(body, &fields)
	return fields, err
}

// ReadValue itself is only valid until the next decoder operation. Use its
// offsets into the original immutable input instead, with capacity capped so
// appending cannot overwrite an adjacent field or the trace's original body.
func unmarshalView(src []byte, dst any) error {
	views := json.UnmarshalFromFunc(func(d *jsontext.Decoder, v *jsontext.Value) error {
		raw, err := d.ReadValue()
		if err != nil {
			return err
		}
		end := d.InputOffset()
		*v = src[end-int64(len(raw)) : end : end]
		return nil
	})
	return json.Unmarshal(src, dst, json.WithUnmarshalers(views))
}
