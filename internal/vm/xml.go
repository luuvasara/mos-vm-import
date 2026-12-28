package vm

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// node is one element of a definition. A definition is edited as a tree and
// written back, so that everything this package does not know stays as it was,
// namespaces such as qemu: included. encoding/xml cannot do that by itself.
type node struct {
	name xml.Name // Space is the prefix as written
	attr []xml.Attr
	kids []any // *node, string (text) or xml.Comment
}

// Limits of a definition. Unraid's are a few KiB and less than ten deep.
const (
	MaxDefinition = 1 << 20
	maxDepth      = 64
)

func parse(b []byte) (*node, error) {
	if len(b) > MaxDefinition {
		return nil, fmt.Errorf("larger than %d bytes, which no definition is", MaxDefinition)
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	var stack []*node
	var root *node
	for {
		t, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := t.(type) {
		case xml.StartElement:
			n := &node{name: t.Name, attr: slices.Clone(t.Attr)}
			switch {
			case len(stack) > 0:
				p := stack[len(stack)-1]
				p.kids = append(p.kids, n)
			case root != nil:
				return nil, errors.New("more than one outer element")
			default:
				root = n
			}
			stack = append(stack, n)
			if len(stack) > maxDepth {
				return nil, errors.New("nested deeper than any definition is")
			}
		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1].name != t.Name {
				return nil, fmt.Errorf("</%s> closes nothing", t.Name.Local)
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.kids = append(p.kids, string(t))
			}
		case xml.Comment:
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.kids = append(p.kids, t.Copy())
			}
		case xml.Directive:
			return nil, errors.New("a document type declaration is not part of a libvirt definition")
		}
	}
	if root == nil || len(stack) > 0 {
		return nil, errors.New("the file ends in the middle of the definition")
	}
	return root, nil
}

func full(n xml.Name) string {
	if n.Space != "" {
		return n.Space + ":" + n.Local
	}
	return n.Local
}

var (
	textEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\r", "&#13;")
	attrEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "'", "&apos;", "\n", "&#10;", "\r", "&#13;", "\t", "&#9;")
)

func (n *node) write(w *strings.Builder) {
	w.WriteString("<" + full(n.name))
	for _, a := range n.attr {
		w.WriteString(" " + full(a.Name) + "='" + attrEscape.Replace(a.Value) + "'")
	}
	if len(n.kids) == 0 {
		w.WriteString("/>")
		return
	}
	w.WriteString(">")
	for _, k := range n.kids {
		switch k := k.(type) {
		case *node:
			k.write(w)
		case string:
			w.WriteString(textEscape.Replace(k))
		case xml.Comment:
			w.WriteString("<!--" + string(k) + "-->")
		}
	}
	w.WriteString("</" + full(n.name) + ">")
}

// all returns the elements at a path of names below n, ex. "devices", "disk".
func (n *node) all(path ...string) []*node {
	if n == nil {
		return nil
	}
	if len(path) == 0 {
		return []*node{n}
	}
	var out []*node
	for _, k := range n.kids {
		if c, ok := k.(*node); ok && c.name.Space == "" && c.name.Local == path[0] {
			out = append(out, c.all(path[1:]...)...)
		}
	}
	return out
}

// get returns the first element at a path, or nil.
func (n *node) get(path ...string) *node {
	if a := n.all(path...); len(a) > 0 {
		return a[0]
	}
	return nil
}

// val is an attribute's value, "" without the element or the attribute.
func (n *node) val(name string) string {
	if n != nil {
		for _, a := range n.attr {
			if a.Name.Space == "" && a.Name.Local == name {
				return a.Value
			}
		}
	}
	return ""
}

func (n *node) set(name, value string) {
	for i, a := range n.attr {
		if a.Name.Space == "" && a.Name.Local == name {
			n.attr[i].Value = value
			return
		}
	}
	n.attr = append(n.attr, xml.Attr{Name: xml.Name{Local: name}, Value: value})
}

func (n *node) unset(name string) {
	n.attr = slices.DeleteFunc(n.attr, func(a xml.Attr) bool { return a.Name.Space == "" && a.Name.Local == name })
}

func (n *node) text() string {
	if n == nil {
		return ""
	}
	var s strings.Builder
	for _, k := range n.kids {
		if t, ok := k.(string); ok {
			s.WriteString(t)
		}
	}
	return strings.TrimSpace(s.String())
}

func (n *node) setText(s string) { n.kids = []any{s} }

// remove takes a direct child out, with the indentation before it.
func (n *node) remove(c *node) {
	for i, k := range n.kids {
		if k != any(c) {
			continue
		}
		from := i
		if i > 0 {
			if t, ok := n.kids[i-1].(string); ok && strings.TrimSpace(t) == "" {
				from = i - 1
			}
		}
		n.kids = slices.Delete(n.kids, from, i+1)
		return
	}
}

func (n *node) add(name string) *node {
	c := &node{name: xml.Name{Local: name}}
	n.kids = append(n.kids, c)
	return c
}

// empty says that there is nothing but white space inside.
func (n *node) empty() bool {
	for _, k := range n.kids {
		if t, ok := k.(string); !ok || strings.TrimSpace(t) != "" {
			return false
		}
	}
	return true
}
