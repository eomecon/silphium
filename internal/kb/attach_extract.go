package kb

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// extractAttachmentText turns an imported file into searchable text.
//
// Plain UTF-8 (no NUL) files are used as-is. PDFs go through the local
// pdftotext binary when it exists; DOCX files are unzipped and their
// word/document.xml text runs are extracted with the standard library. Any
// other binary (images, spreadsheets, legacy .doc, ...) returns ok=false and
// the caller keeps the metadata placeholder. That branch is the extension
// point for a future OCR or format-specific extractor: return the text and
// the rest of the import pipeline (chunking, search) works unchanged.
func extractAttachmentText(ctx context.Context, path, name, mimeType string, data []byte) (string, bool) {
	text, ok := extractRawAttachmentText(ctx, path, name, mimeType, data)
	if !ok {
		return "", false
	}
	return truncateRunes(text, maxDocRunes), true
}

func extractRawAttachmentText(ctx context.Context, path, name, mimeType string, data []byte) (string, bool) {
	if utf8.Valid(data) && !bytes.ContainsRune(data, 0) {
		return string(data), true
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch {
	case mimeType == "application/pdf" || ext == ".pdf":
		return extractPDFText(ctx, path)
	case mimeType == "application/vnd.openxmlformats-officedocument.wordprocessingml.document" || ext == ".docx":
		return extractDOCXText(data)
	}
	return "", false
}

// extractPDFText shells out to pdftotext (poppler) without any network or
// third-party Go dependency. Missing binary or a failed run falls back to the
// attachment placeholder.
func extractPDFText(ctx context.Context, path string) (string, bool) {
	bin, err := exec.LookPath("pdftotext")
	if err != nil {
		return "", false
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, bin, "-layout", path, "-").Output()
	if err != nil {
		return "", false
	}
	if !utf8.Valid(out) {
		out = bytes.ToValidUTF8(out, []byte("?"))
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return "", false
	}
	return text, true
}

const maxDocxXMLBytes = 32 << 20

// extractDOCXText reads word/document.xml from the DOCX zip and collects the
// <w:t> runs, turning paragraphs into newlines and tabs into tab characters.
func extractDOCXText(data []byte) (string, bool) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", false
	}
	var doc *zip.File
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			doc = f
			break
		}
	}
	if doc == nil {
		return "", false
	}
	rc, err := doc.Open()
	if err != nil {
		return "", false
	}
	defer func() { _ = rc.Close() }()

	dec := xml.NewDecoder(io.LimitReader(rc, maxDocxXMLBytes))
	var b strings.Builder
	inText := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				b.WriteByte('\t')
			case "br", "cr":
				b.WriteByte('\n')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				b.WriteByte('\n')
			}
		case xml.CharData:
			if inText {
				b.Write(t)
			}
		}
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		return "", false
	}
	return text, true
}
