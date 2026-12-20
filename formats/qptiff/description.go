package qptiff

import (
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// descriptionRoot is the root element of every directory's ImageDescription
// (the format note, "Image Description contents").
const descriptionRoot = "PerkinElmer-QPI-ImageDescription"

// maxDepth bounds element nesting in an ImageDescription, so a hostile file
// can't recurse without limit. ScanProfile, the deepest part of a sample's
// description, nests about ten levels.
const maxDepth = 256

// node is one element of an ImageDescription: its name, its trimmed text,
// and its child elements in document order.
type node struct {
	name     string
	text     string
	children []*node
}

// descriptionText is an ImageDescription's text as UTF-8. The TIFF tag
// holds bytes in no stated encoding: they are taken as UTF-8 when they are
// valid UTF-8, else as Windows-1252, tifffile's fallback, so a name such as
// "Präparat" written by a Windows writer reads instead of failing the XML
// parse.
func descriptionText(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	t, err := charmap.Windows1252.NewDecoder().String(s)
	if err != nil {
		return s // unreachable: every byte has a Windows-1252 decoding
	}
	return t
}

// parseDescription parses an ImageDescription into its root element, which
// must be <PerkinElmer-QPI-ImageDescription>.
//
// The samples declare encoding="utf-16" but store single-byte text: the
// writer serializes a string and the TIFF ASCII tag holds its bytes. The
// declaration is ignored: the text, made UTF-8 by descriptionText, is read
// as it is.
func parseDescription(s string) (*node, error) {
	d := xml.NewDecoder(strings.NewReader(descriptionText(s)))
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, fmt.Errorf("no root element: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok {
			if se.Name.Local != descriptionRoot {
				return nil, fmt.Errorf("root element <%s>, want <%s>", se.Name.Local, descriptionRoot)
			}
			return parseElement(d, se, 1)
		}
	}
}

// parseElement reads the element start opened, up to its end.
func parseElement(d *xml.Decoder, start xml.StartElement, depth int) (*node, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("elements nested deeper than %d", maxDepth)
	}
	n := &node{name: start.Name.Local}
	var text strings.Builder
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, fmt.Errorf("<%s>: %w", n.name, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			c, err := parseElement(d, t, depth+1)
			if err != nil {
				return nil, err
			}
			n.children = append(n.children, c)
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			n.text = strings.TrimSpace(text.String())
			return n, nil
		}
	}
}

// leaf reports whether n has no child elements.
func (n *node) leaf() bool { return len(n.children) == 0 }

// child returns n's first child element named name, or nil.
func (n *node) child(name string) *node {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if c.name == name {
			return c
		}
	}
	return nil
}

// value returns the text of n's first child element named name, and whether
// there is one without elements of its own.
func (n *node) value(name string) (string, bool) {
	c := n.child(name)
	if c == nil || !c.leaf() {
		return "", false
	}
	return c.text, true
}

// find returns the first element below n, in document order, for which ok
// holds, or nil.
func (n *node) find(ok func(*node) bool) *node {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if ok(c) {
			return c
		}
		if f := c.find(ok); f != nil {
			return f
		}
	}
	return nil
}
