package smart

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/dengzii/hound/internal/domain"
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
