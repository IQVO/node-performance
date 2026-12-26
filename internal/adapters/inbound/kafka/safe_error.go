package kafka

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Decoder errors quote the bytes they failed on (the CloudEvents SDK's DataAs
// prints the whole `data`), so their text never reaches a log, a span or a
// dead-letter header. describeDecodeError keeps only what locates the problem.
func describeDecodeError(err error) string {
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	var parse *time.ParseError
	switch {
	case errors.As(err, &syntax):
		return fmt.Sprintf("invalid JSON at offset %d", syntax.Offset)
	case errors.As(err, &typ):
		return fmt.Sprintf("field %q is not a %s", typ.Field, typ.Type)
	case errors.As(err, &parse):
		return "invalid timestamp"
	default:
		return "cannot be decoded"
	}
}

// dataError explains why data cannot be decoded into dst without quoting it.
func dataError(data []byte, dst any) error {
	return errors.New(describeDecodeError(json.Unmarshal(data, dst)))
}
