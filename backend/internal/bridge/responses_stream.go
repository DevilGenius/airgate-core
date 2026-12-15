package bridge

import (
	"bytes"
	"encoding/json/jsontext"
	"slices"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

// Responses output_index counts all output items, not just calls. Some
// transports omit it on argument events and refer to the item ID instead.
// Keep arguments private until complete: Messages cannot interleave blocks.
type responseCall struct {
	index  int64
	itemID string
	call
	args   []byte
	closed bool
}

type responseCalls struct {
	items []*responseCall
	bytes int
}

func (s *responseCalls) observe(m, item object, terminal bool) error {
	index := int64(-1)
	if v := m["output_index"]; v != nil {
		n, ok := v.(protocol.JSONNumber)
		if !ok {
			return unsupported("output index")
		}
		var err error
		if index, err = n.Int64(); err != nil || index < 0 {
			return unsupported("output index")
		}
	}
	itemID, callID, name := str(item["id"]), str(item["call_id"]), str(item["name"])
	if itemID == "" {
		itemID = str(m["item_id"])
	}
	if callID == "" {
		callID = str(m["call_id"])
	}
	if name == "" {
		name = str(m["name"])
	}
	if index < 0 && itemID == "" && callID == "" {
		return unsupported("missing tool item identity")
	}
	var found *responseCall
	for _, c := range s.items {
		if index >= 0 && c.index == index || itemID != "" && c.itemID == itemID || callID != "" && c.ID == callID {
			if found != nil {
				return unsupported("ambiguous tool item identity")
			}
			found = c
		}
	}
	if found == nil {
		if len(s.items) >= 128 {
			return unsupported("tool count")
		}
		found = &responseCall{index: index}
		s.items = append(s.items, found)
	}
	if index >= 0 {
		if found.index >= 0 && found.index != index {
			return unsupported("inconsistent tool index")
		}
		found.index = index
	}
	for _, field := range []struct {
		dst   *string
		value string
	}{{&found.itemID, itemID}, {&found.ID, callID}, {&found.Name, name}} {
		if field.value == "" {
			continue
		}
		if len(field.value) > 1024 || *field.dst != "" && *field.dst != field.value {
			return unsupported("inconsistent tool identity")
		}
		*field.dst = field.value
	}
	var appendArgs string
	if m["type"] == "response.function_call_arguments.delta" {
		delta, ok := m["delta"].(string)
		if !ok || found.closed {
			return unsupported("unexpected tool delta")
		}
		appendArgs = delta
	} else {
		value := item["arguments"]
		if item == nil {
			value = m["arguments"]
		}
		if value != nil && value != "" {
			snapshot, ok := value.(string)
			if !ok || !bytes.HasPrefix([]byte(snapshot), found.args) {
				return unsupported("inconsistent tool arguments")
			}
			appendArgs = snapshot[len(found.args):]
		}
		found.closed = terminal || m["type"] == "response.output_item.done" || m["type"] == "response.function_call_arguments.done"
	}
	s.bytes += len(appendArgs)
	if s.bytes > 4<<20 {
		return unsupported("tool size")
	}
	found.args = append(found.args, appendArgs...)
	return nil
}

// A snapshot can complete a previously emitted prefix, but cannot retract it.
func (r *Response) mergeText(start int, snapshot string) error {
	if snapshot == "" {
		return nil
	}
	prefix := r.text.String()[start:]
	if !strings.HasPrefix(snapshot, prefix) {
		return unsupported("inconsistent response deltas")
	}
	r.text.WriteString(snapshot[len(prefix):])
	return nil
}

func (r *Response) finishResponses(final object) error {
	if final == nil || final["error"] != nil || final["status"] == "failed" {
		return unsupported("response terminal")
	}
	r.metadata(final)
	if final["output"] != nil || final["output_text"] != nil {
		full := Response{From: r.From}
		if err := full.readDocument(final); err != nil {
			return err
		}
		if err := r.mergeText(0, full.text.String()); err != nil {
			return err
		}
		if r.reasoning.Len() == 0 && full.reasoning.Len() > 0 {
			r.appendReasoning(full.reasoning.String())
		}
		for _, v := range list(final["output"]) {
			item := obj(v)
			if item["type"] != "function_call" {
				continue
			}
			// A partial terminal snapshot can compact indices. Match by ID.
			if err := r.responseTools.observe(nil, item, true); err != nil {
				return err
			}
		}
	} else if r.text.Len() == 0 && r.reasoning.Len() == 0 && len(r.responseTools.items) == 0 {
		return unsupported("empty response terminal")
	}
	slices.SortStableFunc(r.responseTools.items, func(a, b *responseCall) int {
		if a.index == b.index {
			return 0
		}
		if b.index < 0 || a.index >= 0 && a.index < b.index {
			return -1
		}
		return 1
	})
	for _, item := range r.responseTools.items {
		if !jsontext.Value(item.args).IsValid() {
			return unsupported("incomplete tool arguments")
		}
		item.Arguments = string(item.args)
		r.calls = append(r.calls, item.call)
	}
	return nil
}
