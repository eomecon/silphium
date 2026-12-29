package kb

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func makeDocx(t *testing.T, documentXML string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}
	if _, err := w.Write([]byte(documentXML)); err != nil {
		t.Fatalf("zip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestExtractAttachmentTextPlainUTF8(t *testing.T) {
	data := []byte("# 标题\n\n正文 content\n")
	text, ok := extractAttachmentText(context.Background(), "note.md", "note.md", "text/markdown", data)
	if !ok || text != string(data) {
		t.Fatalf("plain text extraction = %q, %v", text, ok)
	}
}

func TestExtractAttachmentTextDOCX(t *testing.T) {
	data := makeDocx(t, `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:r><w:t>部署手册</w:t></w:r></w:p>
    <w:p><w:r><w:t xml:space="preserve">先运行 </w:t></w:r><w:r><w:t>make check</w:t></w:r><w:r><w:tab/><w:t>再发布。</w:t></w:r></w:p>
  </w:body>
</w:document>`)
	text, ok := extractAttachmentText(context.Background(), "manual.docx", "manual.docx",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document", data)
	if !ok {
		t.Fatal("docx extraction failed")
	}
	for _, want := range []string{"部署手册", "make check", "再发布"} {
		if !strings.Contains(text, want) {
			t.Fatalf("docx text missing %q: %q", want, text)
		}
	}
	if strings.Contains(text, "<w:") {
		t.Fatalf("docx text leaked XML: %q", text)
	}
}

func TestExtractAttachmentTextBinaryFallsBack(t *testing.T) {
	data := []byte{0x89, 'P', 'N', 'G', 0x00, 0xff, 0xfe}
	if text, ok := extractAttachmentText(context.Background(), "a.png", "a.png", "image/png", data); ok || text != "" {
		t.Fatalf("png should stay placeholder, got %q, %v", text, ok)
	}
}

func TestExtractPDFTextUsesLocalBinaryWhenPresent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub test is unix-only")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\nprintf '来自 PDF 的正文 pdf body\\n'\n"
	if err := os.WriteFile(filepath.Join(dir, "pdftotext"), []byte(script), 0o755); err != nil {
		t.Fatalf("write stub: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	text, ok := extractPDFText(context.Background(), "/tmp/whatever.pdf")
	if !ok || !strings.Contains(text, "pdf body") {
		t.Fatalf("pdf extraction = %q, %v", text, ok)
	}
}

func TestExtractPDFTextMissingBinaryFallsBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PATH stub test is unix-only")
	}
	t.Setenv("PATH", t.TempDir())
	if text, ok := extractPDFText(context.Background(), "/tmp/whatever.pdf"); ok || text != "" {
		t.Fatalf("missing pdftotext should fall back, got %q, %v", text, ok)
	}
}
