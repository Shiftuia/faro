package decode

import (
	"encoding/json"
	"fmt"
)

const (
	eventsPageSchema = "faro/api-read.v1#/$defs/events_page"
	eventSchema      = "faro/event.v1"
)

// DecodeEventsPage decodes the answer of GET /v1/events one item at a time, so one event the contract refuses does
// not stop a reader of the stream. The envelope (schema, last_seq, items being a list) is checked as the page
// contract has it and a failure there fails the whole answer; each item is then decoded as faro/event.v1. It returns
// the page holding only the items that conform, with the server's last_seq, and one error per refused item naming it
// ("event <seq>"), in the order the server sent them.
func DecodeEventsPage(data []byte) (page []byte, refused []error, err error) {
	if _, err := parseStrictObject(data, MaxReadAnswerBytes); err != nil {
		return nil, nil, boundError(err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return nil, nil, boundError(err)
	}
	// The envelope is decoded with an empty list where the items are a list, so only the items' shape is left out.
	var items []json.RawMessage
	envelope := members
	if json.Unmarshal(members["items"], &items) == nil {
		envelope = make(map[string]json.RawMessage, len(members))
		for k, v := range members {
			envelope[k] = v
		}
		envelope["items"] = json.RawMessage("[]")
	}
	probe, err := json.Marshal(envelope)
	if err != nil {
		return nil, nil, boundError(err)
	}
	if _, err := boundedDecoders[eventsPageSchema](probe, MaxReadAnswerBytes, false); err != nil {
		return nil, nil, err
	}
	kept := make([]json.RawMessage, 0, len(items))
	for i, item := range items {
		if _, err := boundedDecoders[eventSchema](item, DefaultMaxMessageBytes, false); err != nil {
			refused = append(refused, boundError(fmt.Errorf("%s: %w", eventName(i, item), err)))
			continue
		}
		kept = append(kept, item)
	}
	if members["items"], err = json.Marshal(kept); err != nil {
		return nil, nil, boundError(err)
	}
	page, err = json.Marshal(members)
	return page, refused, boundError(err)
}

// eventName is how a refusal names an item: its seq when it carries one, else its place in the page.
func eventName(index int, item json.RawMessage) string {
	var head struct {
		Seq json.Number `json:"seq"`
	}
	if json.Unmarshal(item, &head) == nil && head.Seq != "" {
		return "event " + string(head.Seq)
	}
	return fmt.Sprintf("item %d", index)
}
