package amqp

import (
	"errors"
	"fmt"
)

// Message is a message with its sections apart. Body is the body's sections as
// they were written, footer included: nothing here has a reason to change a
// body, and a round trip that decodes one could.
type Message struct {
	Header      []any
	DeliveryAnn Map
	MessageAnn  Map
	Properties  []any
	AppProps    Map
	Body        []byte
}

// Section descriptors.
const (
	secHeader = 0x70 + iota
	secDeliveryAnn
	secMessageAnn
	secProperties
	secAppProps
	secData
	secSequence
	secValue
	secFooter
)

// The fields of the properties section.
const (
	PropMessageID = iota
	PropUserID
	PropTo
	PropSubject
	PropReplyTo
	PropCorrelationID
	PropContentType
	PropContentEncoding
	PropAbsoluteExpiry
	PropCreationTime
	PropGroupID
	PropGroupSequence
	PropReplyToGroupID
	propCount
)

func field(list []any, i int) any {
	if i < len(list) {
		return list[i]
	}
	return nil
}

// Property is one field of the properties section, nil when absent.
func (m *Message) Property(i int) any { return field(m.Properties, i) }

func (m *Message) SetProperty(i int, v any) {
	for len(m.Properties) <= i {
		m.Properties = append(m.Properties, nil)
	}
	m.Properties[i] = v
}

// ParseMessage reads a message's sections.
func ParseMessage(b []byte) (*Message, error) {
	m := &Message{}
	for len(b) > 0 {
		start := b
		v, rest, err := Decode(b)
		if err != nil {
			return nil, err
		}
		b = rest
		d, ok := v.(Described)
		code, isInt := Int(d.Descriptor)
		if !ok || !isInt {
			return nil, errors.New("a message section has no numeric descriptor")
		}
		switch code {
		case secHeader:
			m.Header, _ = d.Value.([]any)
		case secDeliveryAnn:
			m.DeliveryAnn, _ = d.Value.(Map)
		case secMessageAnn:
			m.MessageAnn, _ = d.Value.(Map)
		case secProperties:
			m.Properties, _ = d.Value.([]any)
		case secAppProps:
			m.AppProps, _ = d.Value.(Map)
		case secData, secSequence, secValue, secFooter:
			m.Body = append(m.Body, start[:len(start)-len(rest)]...)
		default:
			return nil, fmt.Errorf("0x%02x is not a message section", code)
		}
	}
	return m, nil
}

// Bytes writes the message.
func (m *Message) Bytes() []byte {
	var b []byte
	section := func(code int, v any) { b = Encode(b, Described{uint64(code), v}) }
	if len(m.Header) > 0 {
		section(secHeader, m.Header)
	}
	if len(m.DeliveryAnn) > 0 {
		section(secDeliveryAnn, m.DeliveryAnn)
	}
	if len(m.MessageAnn) > 0 {
		section(secMessageAnn, m.MessageAnn)
	}
	if len(m.Properties) > 0 {
		section(secProperties, m.Properties)
	}
	if len(m.AppProps) > 0 {
		section(secAppProps, m.AppProps)
	}
	return append(b, m.Body...)
}

// DataBody is a body of one data section.
func DataBody(data []byte) []byte { return Encode(nil, Described{uint64(secData), data}) }

// ValueBody is a body of one amqp-value section.
func ValueBody(v any) []byte { return Encode(nil, Described{uint64(secValue), v}) }

// Value is the body's amqp-value, nil when it has none.
func (m *Message) Value() any {
	v, _, err := Decode(m.Body)
	if d, ok := v.(Described); err == nil && ok {
		if code, _ := Int(d.Descriptor); code == secValue {
			return d.Value
		}
	}
	return nil
}

// Data is the body's data sections, joined.
func (m *Message) Data() []byte {
	var out []byte
	for _, d := range m.DataSections() {
		out = append(out, d...)
	}
	return out
}

func (m *Message) DataSections() [][]byte {
	var out [][]byte
	for b := m.Body; len(b) > 0; {
		v, rest, err := Decode(b)
		if err != nil {
			break
		}
		b = rest
		d, _ := v.(Described)
		if code, _ := Int(d.Descriptor); code == secData {
			if data, ok := d.Value.([]byte); ok {
				out = append(out, data)
			}
		}
	}
	return out
}

// BatchFormat is Microsoft's message format for several messages in one
// transfer: each data section is an encoded message.
const BatchFormat = 0x80013700

// Unpack is the messages in one transfer's payload.
func Unpack(format uint32, payload []byte) ([]*Message, error) {
	m, err := ParseMessage(payload)
	if err != nil {
		return nil, err
	}
	switch format {
	case 0:
		return []*Message{m}, nil
	case BatchFormat:
	default:
		return nil, fmt.Errorf("message format 0x%x is not one this server reads", format)
	}
	var out []*Message
	for _, d := range m.DataSections() {
		one, err := ParseMessage(d)
		if err != nil {
			return nil, err
		}
		out = append(out, one)
	}
	return out, nil
}
