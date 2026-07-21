package smart

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"strings"

	"github.com/dengzii/hound/internal/domain"
)

type xmlNode struct {
	Name        xml.Name
	Attributes  []xml.Attr
	Parts       []xmlPart
	Children    []*xmlNode
	Path        string
	childCounts map[string]int
}

type xmlPart struct {
	Text  string
	Child *xmlNode
}

type xmlUnit struct {
	Text    string
	Path    string
	Element string
	Parent  string
}

func extractXML(ctx context.Context, source io.Reader) ([]domain.PreprocessedSection, error) {
	root, err := parseXMLTree(ctx, source)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return nil, fmt.Errorf("XML contains no root element")
	}

	units := xmlStructuralUnits(root)
	sections := make([]domain.PreprocessedSection, 0, len(units))
	for _, unit := range units {
		sections = append(sections, domain.PreprocessedSection{
			Content: unit.Text,
			Metadata: map[string]any{
				"document_type": "xml",
				"xml_element":   unit.Element,
				"xml_path":      unit.Path,
				"xml_parent":    unit.Parent,
			},
		})
	}
	return sections, nil
}

func parseXMLTree(ctx context.Context, source io.Reader) (*xmlNode, error) {
	decoder := xml.NewDecoder(source)
	decoder.Strict = true
	var root *xmlNode
	stack := make([]*xmlNode, 0, 8)
	for tokenIndex := 0; ; tokenIndex++ {
		if tokenIndex%128 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch value := token.(type) {
		case xml.StartElement:
			if len(stack) == 0 && root != nil {
				return nil, fmt.Errorf("XML contains multiple root elements")
			}
			node := &xmlNode{
				Name:        value.Name,
				Attributes:  append([]xml.Attr(nil), value.Attr...),
				childCounts: make(map[string]int),
			}
			if len(stack) == 0 {
				node.Path = "/" + value.Name.Local + "[1]"
				root = node
			} else {
				parent := stack[len(stack)-1]
				parent.childCounts[value.Name.Local]++
				node.Path = fmt.Sprintf("%s/%s[%d]", parent.Path, value.Name.Local, parent.childCounts[value.Name.Local])
				parent.Children = append(parent.Children, node)
				parent.Parts = append(parent.Parts, xmlPart{Child: node})
			}
			stack = append(stack, node)
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].Parts = append(stack[len(stack)-1].Parts, xmlPart{Text: string(value)})
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return root, nil
}

func xmlStructuralUnits(root *xmlNode) []xmlUnit {
	nodes := []*xmlNode{root}
	if repeatedXMLChildren(root.Children) {
		nodes = root.Children
	}
	units := make([]xmlUnit, 0, len(nodes))
	for _, node := range nodes {
		if text := renderXMLNode(node); text != "" {
			units = append(units, xmlUnit{
				Text:    text,
				Path:    node.Path,
				Element: node.Name.Local,
				Parent:  parentXMLPath(node.Path),
			})
		}
	}
	return units
}

func repeatedXMLChildren(children []*xmlNode) bool {
	if len(children) < 2 {
		return false
	}
	name := children[0].Name
	for _, child := range children[1:] {
		if child.Name != name {
			return false
		}
	}
	return true
}

func renderXMLNode(node *xmlNode) string {
	lines := make([]string, 0, len(node.Attributes)+len(node.Parts))
	if attributes := renderXMLAttributes(node); attributes != "" {
		lines = append(lines, attributes)
	}
	for _, part := range node.Parts {
		if part.Child != nil {
			if rendered := renderXMLNode(part.Child); rendered != "" {
				lines = append(lines, rendered)
			}
			continue
		}
		if rendered := renderXMLText(node.Name.Local, part.Text); rendered != "" {
			lines = append(lines, rendered)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func renderXMLAttributes(node *xmlNode) string {
	lines := make([]string, 0, len(node.Attributes))
	for _, attribute := range node.Attributes {
		if strings.HasPrefix(attribute.Name.Local, "xmlns") || attribute.Name.Space == "xmlns" {
			continue
		}
		value := strings.Join(strings.Fields(attribute.Value), " ")
		if value != "" {
			lines = append(lines, "@"+attribute.Name.Local+": "+value)
		}
	}
	return strings.Join(lines, "\n")
}

func renderXMLText(element, value string) string {
	text := strings.Join(strings.Fields(value), " ")
	if text != "" {
		return element + ": " + text
	}
	return ""
}

func parentXMLPath(path string) string {
	index := strings.LastIndex(path, "/")
	if index <= 0 {
		return ""
	}
	return path[:index]
}
