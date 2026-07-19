package smart

import (
	"reflect"
	"strings"
	"testing"
)

func TestWikipediaPlainHeadingCases(t *testing.T) {
	tests := []struct {
		name    string
		lines   []string
		index   int
		heading string
		ok      bool
	}{
		{name: "blank after heading", lines: []string{"lead", "", "历史", "", "body"}, index: 2, heading: "历史", ok: true},
		{name: "body immediately follows", lines: []string{"lead", "", "防灾措施", "body"}, index: 2, heading: "防灾措施", ok: true},
		{name: "semantic heading may be indented", lines: []string{"lead", "", " 延伸閱讀 ", "link"}, index: 2, heading: "延伸閱讀", ok: true},
		{name: "trailing colon", lines: []string{"lead", "", "历史：", "body"}, index: 2, heading: "历史", ok: true},
		{name: "no leading blank", lines: []string{"lead", "历史", "body"}, index: 1, ok: false},
		{name: "sentence", lines: []string{"lead", "", "这是一个完整句子。", "body"}, index: 2, ok: false},
		{name: "long unseparated line", lines: []string{"lead", "", strings.Repeat("长", 33), "body"}, index: 2, ok: false},
		{name: "numeric table cell", lines: []string{"lead", "", "071", "body"}, index: 2, ok: false},
		{name: "single character", lines: []string{"lead", "", "巴", "body"}, index: 2, ok: false},
		{name: "list item", lines: []string{"lead", "", "* 项目", "body"}, index: 2, ok: false},
		{name: "category", lines: []string{"lead", "", "Category:测试", "body"}, index: 2, ok: false},
		{name: "no following content", lines: []string{"lead", "", "历史"}, index: 2, ok: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			heading, ok := wikipediaPlainHeading(test.lines, test.index)
			if heading != test.heading || ok != test.ok {
				t.Fatalf("wikipediaPlainHeading() = (%q, %t), want (%q, %t)", heading, ok, test.heading, test.ok)
			}
		})
	}
}

func TestWikipediaSemanticHeadingCases(t *testing.T) {
	tests := []struct {
		line    string
		heading string
		ok      bool
	}{
		{line: "參考文獻", heading: "參考文獻", ok: true},
		{line: " 外部連結： ", heading: "外部連結", ok: true},
		{line: "站外链接", heading: "站外链接", ok: true},
		{line: "官方网站", heading: "官方网站", ok: false},
		{line: "历史", heading: "历史", ok: false},
		{line: "", heading: "", ok: false},
	}
	for _, test := range tests {
		heading, ok := wikipediaSemanticHeading(test.line)
		if heading != test.heading || ok != test.ok {
			t.Errorf("wikipediaSemanticHeading(%q) = (%q, %t), want (%q, %t)", test.line, heading, ok, test.heading, test.ok)
		}
	}
}

func TestCleanWikipediaLanguageConverters(t *testing.T) {
	tests := map[string]string{
		"-{zh:通用; zh-cn:简体; zh-tw:繁體}-": "通用",
		"-{zh-cn:简体; zh-tw:繁體}-":        "简体",
		"前-{zh-hans:简体; zh-hant:繁體}-后":  "前简体后",
		"-{云}-":                      "云",
		"-{-{zh-cn:嵌套; zh-tw:巢狀}-}-": "嵌套",
		"-{zh-hans:try {} catch () {}; console.log('a;b');zh-hant:略}-": "try {} catch () {}; console.log('a;b')",
		"-{zh-hans:第一行;\n第二行;zh-hant:略}-":                              "第一行;\n第二行",
		"-{en:English; fr:Francais}-":                                  "en:English; fr:Francais",
		"未闭合-{zh-cn:文本":                                                "未闭合-{zh-cn:文本",
		"没有转换":                                                         "没有转换",
	}
	for input, expected := range tests {
		if actual := cleanWikipediaLanguageConverters(input); actual != expected {
			t.Errorf("cleanWikipediaLanguageConverters(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestCleanWikipediaLinesRemovesNoiseAndKeepsFollowingContent(t *testing.T) {
	input := []string{
		"<div>正文&nbsp;内容</div>",
		"<font color=white>隐藏格式</font><tt>等宽正文</tt>",
		"<ref name=source>引用正文</ref>",
		"&amp;lt;ref name=double&amp;gt;双重转义正文&amp;lt;/ref&amp;gt;",
		"縮略圖|250px|图片说明",
		"|-",
		"*",
		"普通 | 内容",
		"Category:测试",
		"Category:示例",
		"G",
		"",
		"分类之后的正文",
	}
	actual := cleanWikipediaLines(input)
	if !strings.Contains(actual[0], "正文") || !strings.Contains(actual[0], "内容") || strings.Contains(actual[0], "div") {
		t.Fatalf("HTML content was not normalized: %q", actual[0])
	}
	if actual[1] != "隐藏格式等宽正文" || actual[2] != "引用正文" || actual[3] != "双重转义正文" {
		t.Fatalf("additional HTML tags were not removed: %#v", actual[:4])
	}
	for _, index := range []int{4, 5, 6, 8, 9, 10} {
		if actual[index] != "" {
			t.Errorf("noise line %d was preserved: %q", index, actual[index])
		}
	}
	if actual[7] != "普通 | 内容" || actual[12] != "分类之后的正文" {
		t.Fatalf("valid content was removed: %#v", actual)
	}
}

func TestCleanWikipediaInlineMediaPreservesCaptions(t *testing.T) {
	tests := map[string]string{
		"正文 280px|right|thumb|200px|图像说明 后续": "正文 图像说明 后续",
		"alt=A map of Asia|thumb|地图说明":       "地图说明",
		"右|缩略图|伍迪·盖瑟瑞，1988年入选。":              "伍迪·盖瑟瑞，1988年入选。",
		"1982年漫画大会|thumb|right":              "1982年漫画大会",
		"  200px|thumb|right|缩进说明":           "  缩进说明",
		"普通正文":                               "普通正文",
	}
	for input, expected := range tests {
		if actual := cleanWikipediaInlineMarkup(input); actual != expected {
			t.Errorf("cleanWikipediaInlineMarkup(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestExtractWikipediaDoesNotTurnMediaCaptionIntoHeading(t *testing.T) {
	sections, err := extractWikipedia("百科正文。\n\n200px|thumb|right|图片说明\n\n后续正文。", "")
	if err != nil {
		t.Fatalf("extract Wikipedia media caption: %v", err)
	}
	if len(sections) != 1 || sections[0].Metadata["section"] != "Lead" || !strings.Contains(sections[0].Content, "图片说明") {
		t.Fatalf("media caption became a section heading: %#v", sections)
	}
}

func TestExtractWikipediaRemovesMultilineHTMLTags(t *testing.T) {
	sections, err := extractWikipedia("正文 <table\n style=\"width:100%\">表格内容</table>", "")
	if err != nil {
		t.Fatalf("extract Wikipedia multiline HTML: %v", err)
	}
	if len(sections) != 1 || strings.Contains(sections[0].Content, "<table") || !strings.Contains(sections[0].Content, "表格内容") {
		t.Fatalf("multiline HTML tag was not removed: %#v", sections)
	}
}

func TestCleanWikipediaInlineTablePreservesCellText(t *testing.T) {
	input := `生涯 {|border=1 |- style="background:gray" align=middle |年度||rowspan="2"|球队||场次 |- align=middle |2020||A队||colspan="2"|- |}`
	actual := cleanWikipediaInlineMarkup(input)
	for _, expected := range []string{"生涯", "年度", "球队", "场次", "2020", "A队", "-"} {
		if !strings.Contains(actual, expected) {
			t.Errorf("cleaned table does not contain %q: %q", expected, actual)
		}
	}
	for _, residue := range []string{"{|", "|-", "|}", "rowspan", "colspan", "style=", "align="} {
		if strings.Contains(actual, residue) {
			t.Errorf("cleaned table contains %q: %q", residue, actual)
		}
	}
}

func TestCleanWikipediaInlineMarkupRecognizesImplicitTableRows(t *testing.T) {
	for _, input := range []string{
		"1984-85||29||10",
		"年度||球队||场次||进球",
	} {
		actual := cleanWikipediaInlineMarkup(input)
		if strings.Contains(actual, "||") || !strings.Contains(actual, " | ") {
			t.Errorf("implicit table row was not normalized: %q", actual)
		}
	}
	if actual := cleanWikipediaInlineMarkup("return left || right"); actual != "return left || right" {
		t.Fatalf("programming expression was treated as a table: %q", actual)
	}
}

func TestCleanWikipediaLinesTracksMultilineTables(t *testing.T) {
	actual := cleanWikipediaLines([]string{
		`{| class="wikitable"`,
		`| 年度 || rowspan="2"|球队 || 场次`,
		`|-`,
		`| 2020 || A队 || colspan="2"|-`,
		`|}`,
		`表格后的正文`,
	})
	joined := strings.Join(actual, "\n")
	for _, expected := range []string{"年度", "球队", "场次", "2020", "A队", "表格后的正文"} {
		if !strings.Contains(joined, expected) {
			t.Errorf("cleaned multiline table does not contain %q: %q", expected, joined)
		}
	}
	for _, residue := range []string{"{|", "|-", "|}", "||", "rowspan", "colspan"} {
		if strings.Contains(joined, residue) {
			t.Errorf("cleaned multiline table contains %q: %q", residue, joined)
		}
	}
}

func TestWikipediaNoiseClassifiers(t *testing.T) {
	categoryTests := map[string]bool{
		"Category:One":    true,
		"分类:示例":           true,
		"分類:示例":           true,
		"category theory": false,
	}
	for value, expected := range categoryTests {
		if actual := wikipediaCategoryLine(value); actual != expected {
			t.Errorf("wikipediaCategoryLine(%q) = %t, want %t", value, actual, expected)
		}
	}
	media := []string{"File:Example.png", "Image:Example.png", "文件:示例.jpg", "檔案:示例.jpg", "缩略图|250px", "縮略圖|250px", "thumb|right", "__TOC__", "__NOTOC__"}
	for _, value := range media {
		if !wikipediaMediaPlaceholder(value) {
			t.Errorf("wikipediaMediaPlaceholder(%q) = false", value)
		}
	}
	markup := []string{"*", "#", "|-", "|}", "{| class=\"wikitable\"", "!!"}
	for _, value := range markup {
		if !wikipediaMarkupOnlyLine(value) {
			t.Errorf("wikipediaMarkupOnlyLine(%q) = false", value)
		}
	}
	if wikipediaMediaPlaceholder("普通正文") || wikipediaMarkupOnlyLine("普通 | 正文") {
		t.Fatal("valid text was classified as Wikipedia noise")
	}
}

func TestExtractWikipediaRejectsInvalidUTF8(t *testing.T) {
	if _, err := extractWikipedia(string([]byte{0xff, 0xfe}), ""); err == nil || !strings.Contains(err.Error(), "valid UTF-8") {
		t.Fatalf("expected UTF-8 validation error, got %v", err)
	}
}

func TestCleanWikipediaLinesPreservesInputLengthAndPositions(t *testing.T) {
	input := []string{"正文", "Category:测试", "", "后续"}
	actual := cleanWikipediaLines(input)
	if len(actual) != len(input) || !reflect.DeepEqual(actual, []string{"正文", "", "", "后续"}) {
		t.Fatalf("cleanWikipediaLines() = %#v", actual)
	}
}
