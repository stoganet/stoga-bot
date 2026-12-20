package agent

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
)

// DecodeInput decodes the model's input into v. It rejects fields the schema does not have, so the model learns they
// do nothing.
func DecodeInput(input json.RawMessage, v any) error {
	// The decoder's error can quote the input, so it is not passed on.
	if err := jsonv2.Unmarshal(input, v, jsonv2.RejectUnknownMembers(true)); err != nil {
		return errors.New("invalid input: want a JSON object with only the fields of the tool's schema")
	}
	return nil
}

// EncodeOutput encodes a tool's output for the model.
func EncodeOutput(v any) (string, error) {
	b, err := jsonv2.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode output: %w", err)
	}
	return string(b), nil
}
