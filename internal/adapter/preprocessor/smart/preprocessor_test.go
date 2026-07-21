package smart

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dengzii/hound/internal/domain"
	pdfreader "github.com/ledongthuc/pdf"
)

func TestPreprocessNormalizesTextAndRecordsStrategy(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Content:  "  first\r\nsecond\x00  ",
		MIMEType: "text/plain",
	}, domain.PreprocessingOptions{})
	if err != nil {
		t.Fatalf("preprocess text: %v", err)
	}
	if result.Strategy != "text" || len(result.Sections) != 1 || result.Sections[0].Content != "first\nsecond" {
		t.Fatalf("unexpected preprocessed text: %#v", result)
	}
	if result.Sections[0].Metadata["preprocessing_strategy"] != "text" || result.Sections[0].Metadata["offset_basis"] != "preprocessed_text" {
		t.Fatalf("unexpected preprocessing metadata: %#v", result.Sections[0].Metadata)
	}
}

func TestPreprocessMarkdownProducesHeadingSections(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Content:  "# Overview\n\nOverview body.\n\n## Details\n\nDetailed body.",
		MIMEType: "text/markdown",
	}, domain.PreprocessingOptions{})
	if err != nil {
		t.Fatalf("preprocess Markdown: %v", err)
	}
	if len(result.Sections) != 2 || result.Sections[0].Metadata["section"] != "Overview" || result.Sections[1].Metadata["section"] != "Details" {
		t.Fatalf("unexpected Markdown sections: %#v", result.Sections)
	}
}

func TestPreprocessMarkdownBuildsHierarchyAndStripsCollectorEnvelope(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Content: "# Guide\n\n- 来源：https://example.test\n- 抓取时间：2026-07-19\n\n---\n\nGuide\nSearch\nDocumentation\n\n## Install\n\n### Windows\n\nRun setup.\n\n这份文档对您有帮助吗？\n\n### On this page\nInstallWindows",
		Source:  &domain.DocumentSource{Filename: "guide.md"},
	}, domain.PreprocessingOptions{})
	if err != nil {
		t.Fatalf("preprocess collected Markdown: %v", err)
	}
	if len(result.Sections) != 1 || strings.Contains(result.Sections[0].Content, "抓取时间") || strings.Contains(result.Sections[0].Content, "Search") || strings.Contains(result.Sections[0].Content, "On this page") {
		t.Fatalf("collector envelope was not removed: %#v", result.Sections)
	}
	if got := result.Sections[0].Metadata["section_path"]; !reflect.DeepEqual(got, []string{"Guide", "Install", "Windows"}) {
		t.Fatalf("unexpected Markdown hierarchy: %#v", got)
	}
}

func TestPreprocessMarkdownDropsHeadingOnlySectionsAndKeepsHierarchy(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Content:  "# Guide\n\nIntroduction.\n\n## Empty parent\n\n### Details\n\nDetailed body.\n\n## Empty tail",
		MIMEType: "text/markdown",
	}, domain.PreprocessingOptions{})
	if err != nil {
		t.Fatalf("preprocess Markdown with empty headings: %v", err)
	}
	if len(result.Sections) != 2 || result.Sections[0].Metadata["section"] != "Guide" || result.Sections[1].Metadata["section"] != "Details" {
		t.Fatalf("heading-only sections were not removed: %#v", result.Sections)
	}
	if got := result.Sections[1].Metadata["section_path"]; !reflect.DeepEqual(got, []string{"Guide", "Empty parent", "Details"}) {
		t.Fatalf("empty parent heading was lost from hierarchy: %#v", got)
	}
}

func TestPreprocessMarkdownPreservesHeadingOnlyDocument(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Content:  `# Please use /RWKV-v5/ with the x060 parameter`,
		MIMEType: "text/markdown",
	}, domain.PreprocessingOptions{})
	if err != nil {
		t.Fatalf("preprocess heading-only Markdown: %v", err)
	}
	if len(result.Sections) != 1 || !strings.Contains(result.Sections[0].Content, "x060") {
		t.Fatalf("heading-only document content was lost: %#v", result.Sections)
	}
}

func TestPreprocessWikipediaPreservesLeadAndSectionHierarchy(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Title:   "向量数据库",
		Content: "向量数据库用于存储向量。\n\n== 历史 ==\n\n早期历史。\n\n=== 发展 ===\n\n后续发展。\n\n== 参考文献 ==\n\n参考资料。",
		Metadata: map[string]any{
			"content_type": "encyclopedia",
		},
	}, domain.PreprocessingOptions{Strategy: "wikipedia"})
	if err != nil {
		t.Fatalf("preprocess Wikipedia article: %v", err)
	}
	if result.Strategy != "wikipedia" || len(result.Sections) != 4 {
		t.Fatalf("unexpected Wikipedia sections: %#v", result)
	}
	if result.Sections[0].Metadata["wikipedia_lead"] != true || result.Sections[0].Metadata["section"] != "Lead" {
		t.Fatalf("unexpected Wikipedia lead: %#v", result.Sections[0])
	}
	if result.Sections[0].Metadata["chunk_role"] != "definition" || !reflect.DeepEqual(result.Sections[0].Metadata["retrieval_intents"], []string{"factoid", "definition", "reference"}) {
		t.Fatalf("unexpected Wikipedia lead retrieval metadata: %#v", result.Sections[0].Metadata)
	}
	if got := result.Sections[2].Metadata["section_path"]; !reflect.DeepEqual(got, []string{"历史", "发展"}) {
		t.Fatalf("unexpected nested section path: %#v", got)
	}
	if result.Sections[3].Metadata["wikipedia_section_kind"] != "references" {
		t.Fatalf("unexpected references section metadata: %#v", result.Sections[3].Metadata)
	}
}

func TestPreprocessWikipediaRecognizesCleanTextHeadingsAndRemovesRepeatedTitle(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Title:   "向量数据库",
		Content: "向量数据库\n\n向量数据库用于语义检索。\n\n历史\n\n这是历史章节。\n\n外部链接\n\n项目主页",
	}, domain.PreprocessingOptions{Strategy: "wikipedia"})
	if err != nil {
		t.Fatalf("preprocess clean Wikipedia text: %v", err)
	}
	if len(result.Sections) != 3 || result.Sections[0].Content != "向量数据库用于语义检索。" {
		t.Fatalf("unexpected clean Wikipedia sections: %#v", result.Sections)
	}
	if result.Sections[1].Metadata["section"] != "历史" || result.Sections[2].Metadata["wikipedia_section_kind"] != "navigation" {
		t.Fatalf("unexpected clean Wikipedia section metadata: %#v", result.Sections)
	}
}

func TestPreprocessWikipediaRecognizesHeadingsWithoutTrailingBlankLines(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Title: "熱帶風暴艾濤",
		Content: strings.Join([]string{
			"熱帶風暴艾濤是2009年的熱帶氣旋，-{zh-cn:台湾译名：艾陶; zh-tw:臺灣譯名：艾陶}-。",
			"",
			"氣象歷史",
			"風暴逐漸增強並靠近日本。",
			"",
			"防災措施",
			"縮略圖|250px|風暴降水圖",
			"居民撤離沿海地區。",
			"",
			"參考文獻",
			"氣象年刊。",
			"",
			"外部連結",
			"日本氣象廳資料庫",
			"<center>",
			"*",
			"",
			"Category:2009年太平洋颱風季",
			"Category:影響日本的熱帶氣旋",
		}, "\n"),
	}, domain.PreprocessingOptions{Strategy: "wikipedia"})
	if err != nil {
		t.Fatalf("preprocess cleaned Wikipedia article: %v", err)
	}
	if len(result.Sections) != 5 {
		t.Fatalf("unexpected cleaned Wikipedia sections: %#v", result.Sections)
	}
	sectionNames := make([]any, 0, len(result.Sections))
	for _, section := range result.Sections {
		sectionNames = append(sectionNames, section.Metadata["section"])
	}
	if !reflect.DeepEqual(sectionNames, []any{"Lead", "氣象歷史", "防災措施", "參考文獻", "外部連結"}) {
		t.Fatalf("unexpected section names: %#v", sectionNames)
	}
	if !strings.Contains(result.Sections[0].Content, "台湾译名：艾陶") || strings.Contains(result.Sections[0].Content, "-{zh-cn:") {
		t.Fatalf("language converter residue was not cleaned: %q", result.Sections[0].Content)
	}
	if strings.Contains(result.Sections[2].Content, "縮略圖") || strings.Contains(result.Sections[4].Content, "Category:") ||
		strings.Contains(result.Sections[4].Content, "center") || strings.Contains(result.Sections[4].Content, "*") {
		t.Fatalf("Wikipedia noise was not removed: %#v", result.Sections)
	}
	if result.Sections[3].Metadata["wikipedia_section_kind"] != "references" || result.Sections[4].Metadata["wikipedia_section_kind"] != "navigation" {
		t.Fatalf("unexpected traditional section kinds: %#v", result.Sections)
	}
}

func TestWikipediaSectionKindRecognizesCommonVariants(t *testing.T) {
	tests := map[string]string{
		"資料來源":   "references",
		"研究書目":   "references",
		"註釋":     "references",
		"外部連結":   "navigation",
		"站外連結":   "navigation",
		"畫廊":     "navigation",
		"官網":     "navigation",
		"相關條目":   "navigation",
		" 延伸閱讀 ": "navigation",
		"歷史":     "body",
	}
	for heading, expected := range tests {
		if actual := wikipediaSectionKind(heading); actual != expected {
			t.Errorf("section kind for %q = %q, want %q", heading, actual, expected)
		}
	}
}

func TestPreprocessWikipediaRejectsNumericAndSingleCharacterHeadings(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Content: "百科正文。\n\n071\n071 071 071\n\n巴\n表格残留内容。",
	}, domain.PreprocessingOptions{Strategy: "wikipedia"})
	if err != nil {
		t.Fatalf("preprocess Wikipedia table residue: %v", err)
	}
	if len(result.Sections) != 1 || result.Sections[0].Metadata["section"] != "Lead" {
		t.Fatalf("numeric or single-character row became a heading: %#v", result.Sections)
	}
}

func TestPreprocessWikipediaKeepsItemsUnderEmptyNavigationHeading(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Content: "百科正文。\n\n參閲\n\n 神滅論論戰\n 靈魂\n\n外部連結\n\n官方臉書\n官方網站",
	}, domain.PreprocessingOptions{Strategy: "wikipedia"})
	if err != nil {
		t.Fatalf("preprocess Wikipedia navigation sections: %v", err)
	}
	if len(result.Sections) != 3 {
		t.Fatalf("unexpected navigation sections: %#v", result.Sections)
	}
	if result.Sections[1].Metadata["section"] != "參閲" || result.Sections[1].Metadata["wikipedia_section_kind"] != "navigation" ||
		!strings.Contains(result.Sections[1].Content, "神滅論論戰") {
		t.Fatalf("unexpected see-also section: %#v", result.Sections[1])
	}
	if result.Sections[2].Metadata["section"] != "外部連結" || result.Sections[2].Metadata["wikipedia_section_kind"] != "navigation" ||
		!strings.Contains(result.Sections[2].Content, "官方臉書") {
		t.Fatalf("unexpected external-links section: %#v", result.Sections[2])
	}
}

func TestPreprocessWikipediaRecognizesConsecutiveSemanticHeadings(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Content: "百科正文。\n\n參考文獻\n外部連結\n官方網站",
	}, domain.PreprocessingOptions{Strategy: "wikipedia"})
	if err != nil {
		t.Fatalf("preprocess consecutive Wikipedia headings: %v", err)
	}
	if len(result.Sections) != 2 || result.Sections[1].Metadata["section"] != "外部連結" ||
		result.Sections[1].Metadata["wikipedia_section_kind"] != "navigation" || !strings.Contains(result.Sections[1].Content, "官方網站") {
		t.Fatalf("unexpected consecutive semantic headings: %#v", result.Sections)
	}
}

func TestPreprocessWordPreservesHeadingsAndTableRows(t *testing.T) {
	docx := makeDOCX(t, `
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Overview</w:t></w:r></w:p>
    <w:p><w:r><w:t>First paragraph.</w:t></w:r></w:p>
    <w:tbl><w:tr>
      <w:tc><w:p><w:r><w:t>Name</w:t></w:r></w:p></w:tc>
      <w:tc><w:p><w:r><w:t>Value</w:t></w:r></w:p></w:tc>
    </w:tr></w:tbl>
    <w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>Details</w:t></w:r></w:p>
    <w:p><w:r><w:t>Second paragraph.</w:t></w:r></w:p>
  </w:body>
</w:document>`)
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Content:  string(docx),
		MIMEType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		Source:   &domain.DocumentSource{Filename: "guide.docx"},
	}, domain.PreprocessingOptions{})
	if err != nil {
		t.Fatalf("preprocess DOCX: %v", err)
	}
	if len(result.Sections) != 2 || result.Sections[0].Metadata["section"] != "Overview" || !strings.Contains(result.Sections[0].Content, "Name | Value") {
		t.Fatalf("unexpected Word sections: %#v", result.Sections)
	}
	if result.Sections[1].Metadata["heading_level"] != 2 {
		t.Fatalf("unexpected heading metadata: %#v", result.Sections[1].Metadata)
	}
}

func TestPreprocessXMLProducesStructuralUnits(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Content:  `<catalog><book id="1"><title>Go</title><author>Ada</author></book><book id="2"><title>Rust</title><author>Lin</author></book></catalog>`,
		MIMEType: "application/xml",
	}, domain.PreprocessingOptions{})
	if err != nil {
		t.Fatalf("preprocess XML: %v", err)
	}
	if len(result.Sections) != 2 {
		t.Fatalf("expected two structural units, got %#v", result.Sections)
	}
	if result.Sections[0].Metadata["xml_path"] != "/catalog[1]/book[1]" || result.Sections[1].Metadata["xml_path"] != "/catalog[1]/book[2]" {
		t.Fatalf("unexpected XML paths: %#v", result.Sections)
	}
}

func TestPreprocessPDFProducesPageSections(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Content:  string(makePDF("First page text.", "Second page text.")),
		MIMEType: "application/pdf",
	}, domain.PreprocessingOptions{})
	if err != nil {
		t.Fatalf("preprocess PDF: %v", err)
	}
	if len(result.Sections) != 2 || result.Sections[0].Metadata["page"] != 1 || result.Sections[1].Metadata["page"] != 2 {
		t.Fatalf("unexpected PDF sections: %#v", result.Sections)
	}
	if result.Sections[0].Metadata["text_extractor"] != "native_layout" || result.Sections[0].Metadata["text_quality"] != "good" {
		t.Fatalf("unexpected PDF extraction metadata: %#v", result.Sections[0].Metadata)
	}
}

func TestLayoutPDFTextRestoresLatinSpacesWithoutSpacingChinese(t *testing.T) {
	content := layoutPDFText([]pdfreader.Text{
		{X: 0, Y: 100, W: 28, FontSize: 12, S: "Hello"},
		{X: 34, Y: 100, W: 30, FontSize: 12, S: "world"},
		{X: 0, Y: 80, W: 10, FontSize: 12, S: "中"},
		{X: 12, Y: 80, W: 10, FontSize: 12, S: "文"},
	})
	if content != "Hello world\n中文" {
		t.Fatalf("unexpected layout-aware PDF text: %q", content)
	}
}

func TestPDFTextQualityRejectsConcatenatedLatinText(t *testing.T) {
	quality := analyzePDFTextQuality([]domain.PreprocessedSection{{Content: strings.Repeat("concatenatedlatintext", 30)}})
	if !quality.low() || !slicesContain(quality.Reasons, "concatenated_latin_text") {
		t.Fatalf("expected concatenated Latin quality failure: %#v", quality)
	}
}

func TestPDFTextQualityDistinguishesReplacementWarningsFromFailures(t *testing.T) {
	degraded := analyzePDFTextQuality([]domain.PreprocessedSection{{Content: strings.Repeat("readable paper text ", 100) + strings.Repeat("�", 8)}})
	if degraded.low() || !degraded.degraded() || !slicesContain(degraded.Warnings, "replacement_characters") {
		t.Fatalf("expected degraded replacement-character warning: %#v", degraded)
	}
	formulaHeavy := analyzePDFTextQuality([]domain.PreprocessedSection{{Content: strings.Repeat("readable paper text ", 100) + strings.Repeat("� ", 60)}})
	if formulaHeavy.low() || !formulaHeavy.degraded() {
		t.Fatalf("formula-heavy paper should remain degraded but usable: %#v", formulaHeavy)
	}

	low := analyzePDFTextQuality([]domain.PreprocessedSection{{Content: strings.Repeat("法律正文", 100) + strings.Repeat("�", 100)}})
	if !low.low() || !slicesContain(low.Reasons, "replacement_characters") {
		t.Fatalf("expected replacement-character quality failure: %#v", low)
	}
}

func TestPreprocessPDFFallsBackToConfiguredOCR(t *testing.T) {
	result, err := New(Config{OCRCommand: externalHelperCommand("ocr")}).Preprocess(context.Background(), domain.Document{
		Content:  string(makePDF("")),
		MIMEType: "application/pdf",
	}, domain.PreprocessingOptions{})
	if err != nil {
		t.Fatalf("preprocess empty PDF with OCR fallback: %v", err)
	}
	if len(result.Sections) != 1 || result.Sections[0].Content != "Recovered OCR text." || result.Sections[0].Metadata["text_extractor"] != "external_ocr" {
		t.Fatalf("unexpected OCR fallback sections: %#v", result.Sections)
	}
}

func TestPreprocessLegacyDOCUsesConfiguredConverter(t *testing.T) {
	result, err := New(Config{LegacyDOCCommand: externalHelperCommand("doc")}).Preprocess(context.Background(), domain.Document{
		Content: string([]byte{0xd0, 0xcf, 0x11, 0xe0, 0x00}),
		Source:  &domain.DocumentSource{Filename: "legacy.doc"},
	}, domain.PreprocessingOptions{})
	if err != nil {
		t.Fatalf("preprocess legacy DOC with converter: %v", err)
	}
	if len(result.Sections) != 1 || result.Sections[0].Content != "Converted DOC text." || result.Sections[0].Metadata["text_extractor"] != "external_legacy_doc" {
		t.Fatalf("unexpected legacy DOC sections: %#v", result.Sections)
	}
}

func TestExternalTextCommandRejectsOutputBeyondExtractionLimit(t *testing.T) {
	source := strings.NewReader("input")
	_, err := New(Config{MaxExtractedBytes: 16}).runExternalTextCommand(
		context.Background(),
		externalHelperCommand("large"),
		source,
		int64(source.Len()),
		".txt",
	)
	if err == nil || !strings.Contains(err.Error(), "16-byte extraction limit") {
		t.Fatalf("unexpected external output limit error: %v", err)
	}
}

func TestExternalExtractorHelper(t *testing.T) {
	separator := -1
	for index, argument := range os.Args {
		if argument == "--" {
			separator = index
			break
		}
	}
	if separator < 0 || separator+2 >= len(os.Args) {
		return
	}
	if _, err := os.Stat(os.Args[separator+1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	switch os.Args[separator+2] {
	case "ocr":
		fmt.Fprint(os.Stdout, "Recovered OCR text.")
	case "doc":
		fmt.Fprint(os.Stdout, "Converted DOC text.")
	case "large":
		fmt.Fprint(os.Stdout, strings.Repeat("x", 128))
	default:
		os.Exit(3)
	}
	os.Exit(0)
}

func externalHelperCommand(mode string) []string {
	return []string{os.Args[0], "-test.run=TestExternalExtractorHelper", "--", "{input}", mode}
}

func slicesContain(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}

func TestPDFMarginCleanupRemovesRepeatedHeadersAndPageNumbers(t *testing.T) {
	sections := cleanRepeatedPDFMargins([]domain.PreprocessedSection{
		{Content: "测试法\n第一条 正文一。\n1"},
		{Content: "测试法\n第二条 正文二。\n2"},
		{Content: "测试法\n第三条 正文三。\n3"},
	})
	for _, section := range sections {
		if strings.Contains(section.Content, "测试法") || strings.HasSuffix(section.Content, "1") || strings.HasSuffix(section.Content, "2") || strings.HasSuffix(section.Content, "3") {
			t.Fatalf("repeated PDF margin was not removed: %#v", sections)
		}
	}
}

func TestPDFMarginCleanupRemovesInlineGazetteFooter(t *testing.T) {
	sections := cleanRepeatedPDFMargins([]domain.PreprocessedSection{
		{Content: "第一条 正文未结束—１６２— 全国人民代表大会常务委员会公报２０２１·２"},
		{Content: "第二条 正文。—２—"},
	})
	if sections[0].Content != "第一条 正文未结束" || sections[1].Content != "第二条 正文。" {
		t.Fatalf("inline PDF footer was not removed: %#v", sections)
	}
}

func TestPreprocessStructuredTextFormats(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		content  string
		strategy string
		count    int
		key      string
		value    any
	}{
		{name: "json", filename: "records.json", content: `[{"id":1},{"id":2}]`, strategy: "json", count: 2, key: "record_index", value: 0},
		{name: "jsonl", filename: "records.jsonl", content: "{\"id\":1}\n{\"id\":2}\n", strategy: "jsonl", count: 2, key: "record_line", value: 1},
		{name: "csv", filename: "records.csv", content: "id,name\n1,Alpha\n2,Beta\n", strategy: "csv", count: 2, key: "csv_row", value: 2},
		{name: "code", filename: "main.go", content: "package main\n\nfunc first() {}\n\nfunc second() {}", strategy: "code", count: 3, key: "chunk_role", value: "code"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
				Content: test.content,
				Source:  &domain.DocumentSource{Filename: test.filename},
			}, domain.PreprocessingOptions{})
			if err != nil {
				t.Fatalf("preprocess %s: %v", test.name, err)
			}
			if result.Strategy != test.strategy || len(result.Sections) != test.count || result.Sections[0].Metadata[test.key] != test.value {
				t.Fatalf("unexpected %s sections: %#v", test.name, result)
			}
		})
	}
}

func TestPreprocessHTMLKeepsMainStructureAndDropsNavigation(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Content:  `<html><body><nav>Menu noise</nav><main><h1>Guide</h1><p>Introduction.</p><h2>Install</h2><p>Run setup.</p></main><footer>Footer noise</footer></body></html>`,
		MIMEType: "text/html",
	}, domain.PreprocessingOptions{})
	if err != nil {
		t.Fatalf("preprocess HTML: %v", err)
	}
	if result.Strategy != "html" || len(result.Sections) != 2 || strings.Contains(result.Sections[0].Content, "Menu noise") || strings.Contains(result.Sections[1].Content, "Footer noise") {
		t.Fatalf("unexpected HTML sections: %#v", result.Sections)
	}
	if got := result.Sections[1].Metadata["section_path"]; !reflect.DeepEqual(got, []string{"Guide", "Install"}) {
		t.Fatalf("unexpected HTML hierarchy: %#v", got)
	}
}

func TestPreprocessLegalBuildsArticleHierarchy(t *testing.T) {
	result, err := New(Config{}).Preprocess(context.Background(), domain.Document{
		Title: "测试法",
		Content: strings.Join([]string{
			"测试法",
			"第一编 总则",
			"第一章 基本规定",
			"第一条 为了测试法律切块，制定本法。",
			"第二条 本法适用于测试。依照本法第一条执行。",
			"第一节 特别规定",
			"第三条 本节规定跨层级元数据。",
		}, "\n\n"),
	}, domain.PreprocessingOptions{Strategy: "legal"})
	if err != nil {
		t.Fatalf("preprocess legal document: %v", err)
	}
	if result.Strategy != "legal" || len(result.Sections) != 4 {
		t.Fatalf("unexpected legal sections: %#v", result)
	}
	if result.Sections[0].Metadata["legal_unit_type"] != "preamble" || result.Sections[1].Metadata["article_number"] != "第一条" {
		t.Fatalf("unexpected legal metadata: %#v", result.Sections)
	}
	if got := result.Sections[1].Metadata["section_path"]; !reflect.DeepEqual(got, []string{"第一编 总则", "第一章 基本规定", "第一条"}) {
		t.Fatalf("unexpected first article path: %#v", got)
	}
	if got := result.Sections[3].Metadata["section_path"]; !reflect.DeepEqual(got, []string{"第一编 总则", "第一章 基本规定", "第一节 特别规定", "第三条"}) {
		t.Fatalf("unexpected nested article path: %#v", got)
	}
	if !strings.Contains(result.Sections[2].Content, "依照本法第一条执行") {
		t.Fatalf("inline article reference became a boundary: %#v", result.Sections)
	}
}

func TestLegalPreprocessingCarriesArticleAcrossPDFPages(t *testing.T) {
	sections := extractLegalSections([]domain.PreprocessedSection{
		{Content: "第一章 总则\n第一条 第一页开始，", Metadata: map[string]any{"document_type": "pdf", "page": 1}},
		{Content: "第二页继续并结束。\n第二条 新条文。", Metadata: map[string]any{"document_type": "pdf", "page": 2}},
	})
	if len(sections) != 2 || !strings.Contains(sections[0].Content, "第二页继续") {
		t.Fatalf("legal article did not span pages: %#v", sections)
	}
	if sections[0].Metadata["page_start"] != 1 || sections[0].Metadata["page_end"] != 2 || sections[1].Metadata["page_start"] != 2 {
		t.Fatalf("unexpected page ranges: %#v", sections)
	}
}

func TestLegalPreprocessingRestoresCompactPDFBoundaries(t *testing.T) {
	sections := extractLegalSections([]domain.PreprocessedSection{{
		Content:  "第一章 总则第一条 第一条正文。第二条 第二条正文。依照本法第一条规定处理。第二章 监督第三条 第三条正文。",
		Metadata: map[string]any{"document_type": "pdf", "page": 1},
	}})
	if len(sections) != 3 {
		t.Fatalf("expected three compact PDF articles, got %#v", sections)
	}
	for index, article := range []string{"第一条", "第二条", "第三条"} {
		if sections[index].Metadata["article_number"] != article {
			t.Fatalf("unexpected article boundary at %d: %#v", index, sections[index])
		}
	}
	if !strings.Contains(sections[1].Content, "依照本法第一条规定") {
		t.Fatalf("inline article reference became a boundary: %#v", sections)
	}
	if got := sections[2].Metadata["section_path"]; !reflect.DeepEqual(got, []string{"第二章 监督", "第三条"}) {
		t.Fatalf("unexpected compact PDF hierarchy: %#v", got)
	}
}

func TestLegalPreprocessingRestoresLineStartArticlesWithoutSpaces(t *testing.T) {
	sections := extractLegalSections([]domain.PreprocessedSection{{
		Content:  "第一章 总则\n第一条为了规范测试制定本法。\n第二条本法适用于测试。刑法第三百条后增加一条，作为第三百条之一。",
		Metadata: map[string]any{"document_type": "pdf", "page": 1},
	}})
	if len(sections) != 2 || sections[0].Metadata["article_number"] != "第一条" || sections[1].Metadata["article_number"] != "第二条" {
		t.Fatalf("unexpected compact line-start articles: %#v", sections)
	}
	if !strings.Contains(sections[1].Content, "刑法第三百条后增加一条，作为第三百条之一") {
		t.Fatalf("inline amendment reference was split: %#v", sections)
	}
}

func TestLegalPreprocessingHandlesTOCDivisionsAndAppendix(t *testing.T) {
	sections := extractLegalSections([]domain.PreprocessedSection{{
		Content:  "测试法目 录第一章 总则第二章 分则第一章 总则第一条 第一条正文。第二分编 所有权第四章 一般规定第二条 第二条正文。附 则第三条 第三条正文。",
		Metadata: map[string]any{"document_type": "pdf", "page": 1},
	}})
	if len(sections) != 4 || sections[0].Metadata["legal_unit_type"] != "table_of_contents" {
		t.Fatalf("unexpected TOC sections: %#v", sections)
	}
	if got := sections[2].Metadata["section_path"]; !reflect.DeepEqual(got, []string{"第二分编 所有权", "第四章 一般规定", "第二条"}) {
		t.Fatalf("unexpected division hierarchy: %#v", got)
	}
	if got := sections[3].Metadata["section_path"]; !reflect.DeepEqual(got, []string{"附 则", "第三条"}) {
		t.Fatalf("unexpected appendix hierarchy: %#v", got)
	}
}

func TestLegalPreprocessingSeparatesTrailingExplanation(t *testing.T) {
	sections := extractLegalSections([]domain.PreprocessedSection{{
		Content:  "第一条 正文。第二条 最后一条。关于《测试法（草案）》的说明说明正文。",
		Metadata: map[string]any{"document_type": "pdf", "page": 1},
	}})
	if len(sections) != 3 || sections[2].Metadata["legal_unit_type"] != "supplementary" || strings.Contains(sections[1].Content, "草案") {
		t.Fatalf("trailing explanation was not separated: %#v", sections)
	}
}

func TestLegalPreprocessingSeparatesCompoundAttachments(t *testing.T) {
	sections := extractLegalSections([]domain.PreprocessedSection{{
		Content: strings.Join([]string{
			"第四百五十二条本法自公布之日起施行。",
			"中华人民共和国主席令（第八十三号）",
			"现予公布。",
			"中华人民共和国刑法",
			"（一九九七年三月十四日通过，根据二〇二〇年十二月二十六日修正）",
			"第一条旧版完整文本。",
			"中华人民共和国刑法修正案（十一）",
			"一、修改有关条款。",
			"附件一：",
			"附件正文。",
			"关于《中华人民共和国刑法修正案（十一）（草案）》的说明",
			"说明正文。",
		}, "\n"),
		Metadata: map[string]any{"document_type": "pdf", "page": 120},
	}})
	if len(sections) != 6 {
		t.Fatalf("unexpected compound legal sections: %#v", sections)
	}
	expectedTypes := []string{"article", "presidential_order", "consolidated_version", "amendment", "attachment", "supplementary"}
	for index, expected := range expectedTypes {
		if sections[index].Metadata["legal_unit_type"] != expected {
			t.Fatalf("section %d type = %#v, want %q", index, sections[index].Metadata, expected)
		}
	}
	if strings.Contains(sections[0].Content, "主席令") || sections[0].Metadata["article_number"] != "第四百五十二条" {
		t.Fatalf("compound content leaked into final article: %#v", sections[0])
	}
}

func TestLegalPreprocessingClassifiesAppendixAsAttachment(t *testing.T) {
	sections := extractLegalSections([]domain.PreprocessedSection{{
		Content:  "第一条 正文。\n附录一：\n附录正文。",
		Metadata: map[string]any{"document_type": "pdf", "page": 1},
	}})
	if len(sections) != 2 || sections[1].Metadata["legal_unit_type"] != "attachment" {
		t.Fatalf("appendix was not classified as an attachment: %#v", sections)
	}
}

func TestLegalCompoundHeadingDoesNotReclassifyStandaloneAmendment(t *testing.T) {
	sections := extractLegalSections([]domain.PreprocessedSection{{
		Content:  "中华人民共和国刑法修正案（十二）\n一、将刑法第一百六十五条修改为有关规定。",
		Metadata: map[string]any{"document_type": "pdf", "page": 1},
	}})
	if len(sections) != 1 || sections[0].Metadata["legal_unit_type"] != "preamble" {
		t.Fatalf("standalone amendment title was treated as a trailing attachment: %#v", sections)
	}
}

func TestPreprocessRejectsUnsupportedDocumentsAndLimits(t *testing.T) {
	preprocessor := New(Config{MaxExtractedBytes: 4})
	_, err := preprocessor.Preprocess(context.Background(), domain.Document{Content: "12345"}, domain.PreprocessingOptions{})
	if !errors.Is(err, domain.ErrInvalidArgument) || !strings.Contains(err.Error(), "4-byte extraction limit") {
		t.Fatalf("unexpected extraction limit error: %v", err)
	}
	_, err = New(Config{}).Preprocess(context.Background(), domain.Document{
		Content: string([]byte{0xd0, 0xcf, 0x11, 0xe0, 0x00}),
		Source:  &domain.DocumentSource{Filename: "legacy.doc"},
	}, domain.PreprocessingOptions{})
	if !errors.Is(err, domain.ErrInvalidArgument) || !strings.Contains(err.Error(), "convert the document to DOCX") {
		t.Fatalf("unexpected legacy Word error: %v", err)
	}
	_, err = New(Config{}).Preprocess(context.Background(), domain.Document{Content: "text"}, domain.PreprocessingOptions{Strategy: "unknown"})
	if !errors.Is(err, domain.ErrInvalidArgument) {
		t.Fatalf("expected invalid strategy, got %v", err)
	}
}

func makeDOCX(t *testing.T, documentXML string) []byte {
	t.Helper()
	buffer := &bytes.Buffer{}
	archive := zip.NewWriter(buffer)
	file, err := archive.Create("word/document.xml")
	if err != nil {
		t.Fatalf("create DOCX document: %v", err)
	}
	if _, err := file.Write([]byte(documentXML)); err != nil {
		t.Fatalf("write DOCX document: %v", err)
	}
	if err := archive.Close(); err != nil {
		t.Fatalf("close DOCX archive: %v", err)
	}
	return buffer.Bytes()
}

func makePDF(pageTexts ...string) []byte {
	objects := make([]string, 0, 3+len(pageTexts)*2)
	pageReferences := make([]string, len(pageTexts))
	fontObject := 3 + len(pageTexts)
	firstContentObject := fontObject + 1
	for index := range pageTexts {
		pageReferences[index] = fmt.Sprintf("%d 0 R", 3+index)
	}
	objects = append(objects,
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(pageReferences, " "), len(pageTexts)),
	)
	for index := range pageTexts {
		objects = append(objects, fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 %d 0 R >> >> /Contents %d 0 R >>",
			fontObject, firstContentObject+index,
		))
	}
	objects = append(objects, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for _, pageText := range pageTexts {
		stream := ""
		if pageText != "" {
			stream = fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET", escapePDFText(pageText))
		}
		objects = append(objects, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	}
	buffer := &bytes.Buffer{}
	buffer.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for index, object := range objects {
		offsets[index+1] = buffer.Len()
		fmt.Fprintf(buffer, "%d 0 obj\n%s\nendobj\n", index+1, object)
	}
	xrefOffset := buffer.Len()
	fmt.Fprintf(buffer, "xref\n0 %d\n", len(objects)+1)
	buffer.WriteString("0000000000 65535 f \n")
	for index := 1; index < len(offsets); index++ {
		fmt.Fprintf(buffer, "%010d 00000 n \n", offsets[index])
	}
	fmt.Fprintf(buffer, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xrefOffset)
	return buffer.Bytes()
}

func escapePDFText(value string) string {
	return strings.NewReplacer("\\", "\\\\", "(", "\\(", ")", "\\)").Replace(value)
}
