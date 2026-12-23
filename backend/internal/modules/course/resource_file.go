package course

import (
	"bytes"
	"net/http"
	"path"
	"slices"
	"strings"

	"caveclass/internal/platform/cos"
	"caveclass/internal/platform/errs"
)

var archiveExtensions = map[string]struct{}{
	"zip": {}, "rar": {}, "7z": {},
}

func maxBytesForExtension(ext string, limits cos.Limits) int64 {
	if _, ok := archiveExtensions[ext]; ok {
		return limits.ArchiveMaxBytes
	}
	return limits.DocMaxBytes
}

func normalizeResourceScope(scopeType, chapterKey, sectionKey string) (string, string, string, error) {
	scopeType = strings.ToLower(strings.TrimSpace(scopeType))
	chapterKey = strings.TrimSpace(chapterKey)
	sectionKey = strings.TrimSpace(sectionKey)
	switch scopeType {
	case "", ResourceScopeCourse:
		return ResourceScopeCourse, "", "", nil
	case ResourceScopeChapter:
		if chapterKey == "" {
			return "", "", "", errs.BadRequest("chapterKey is required for chapter scope")
		}
		return ResourceScopeChapter, chapterKey, "", nil
	case ResourceScopeSection:
		if chapterKey == "" || sectionKey == "" {
			return "", "", "", errs.BadRequest("chapterKey and sectionKey are required for section scope")
		}
		return ResourceScopeSection, chapterKey, sectionKey, nil
	default:
		return "", "", "", errs.BadRequest("scopeType must be course, chapter, or section")
	}
}

// 文件内容的几种格式。Office 新格式（docx 等）本身就是 zip，旧格式（doc 等）和加密后的新格式是 OLE。
const (
	contentFormatPDF      = "pdf"
	contentFormatImage    = "image"
	contentFormatZip      = "zip"
	contentFormatOLE      = "ole"
	contentFormatRar      = "rar"
	contentFormatSevenZip = "7z"
	contentFormatText     = "text"
	contentFormatUnknown  = "unknown"
)

// resourceFileType 一种扩展名允许的内容格式，以及存进对象存储的 Content-Type。
type resourceFileType struct {
	contentFormats []string
	mimeType       string // 图片留空，以识别出的为准（把 png 存成 .jpg 很常见）
}

var (
	officeFormats = []string{contentFormatZip, contentFormatOLE}
	imageType     = resourceFileType{contentFormats: []string{contentFormatImage}}
	textType      = resourceFileType{contentFormats: []string{contentFormatText}, mimeType: "text/plain"}
)

// MIME 写死在表里：mime.TypeByExtension 依赖操作系统的登记，换台机器结果可能不同
var resourceFileTypes = map[string]resourceFileType{
	"pdf":  {contentFormats: []string{contentFormatPDF}, mimeType: "application/pdf"},
	"png":  imageType,
	"jpg":  imageType,
	"jpeg": imageType,
	"gif":  imageType,
	"webp": imageType,
	"zip":  {contentFormats: []string{contentFormatZip}, mimeType: "application/zip"},
	"rar":  {contentFormats: []string{contentFormatRar}, mimeType: "application/vnd.rar"},
	"7z":   {contentFormats: []string{contentFormatSevenZip}, mimeType: "application/x-7z-compressed"},
	"doc":  {contentFormats: officeFormats, mimeType: "application/msword"},
	"xls":  {contentFormats: officeFormats, mimeType: "application/vnd.ms-excel"},
	"ppt":  {contentFormats: officeFormats, mimeType: "application/vnd.ms-powerpoint"},
	"docx": {contentFormats: officeFormats, mimeType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
	"xlsx": {contentFormats: officeFormats, mimeType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
	"pptx": {contentFormats: officeFormats, mimeType: "application/vnd.openxmlformats-officedocument.presentationml.presentation"},
	"txt":  textType,
	"md":   textType,
}

// detectContentFormat 只看文件开头的字节判断格式，不看文件名。
func detectContentFormat(head []byte) (contentFormat, mimeType string) {
	switch {
	case bytes.HasPrefix(head, []byte("PK\x03\x04")), bytes.HasPrefix(head, []byte("PK\x05\x06")), bytes.HasPrefix(head, []byte("PK\x07\x08")):
		return contentFormatZip, ""
	case bytes.HasPrefix(head, []byte("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1")):
		return contentFormatOLE, ""
	case bytes.HasPrefix(head, []byte("Rar!\x1A\x07")):
		return contentFormatRar, ""
	case bytes.HasPrefix(head, []byte("7z\xBC\xAF\x27\x1C")):
		return contentFormatSevenZip, ""
	}
	// PDF、图片、文本交给标准库识别
	detected := http.DetectContentType(head)
	switch {
	case detected == "application/pdf":
		return contentFormatPDF, detected
	case detected == "image/png", detected == "image/jpeg", detected == "image/gif", detected == "image/webp":
		return contentFormatImage, detected
	case strings.HasPrefix(detected, "text/"):
		return contentFormatText, detected
	default:
		return contentFormatUnknown, detected
	}
}

// validateResourceFile 依次检查扩展名、大小、内容格式和扩展名是否相符，返回扩展名和要存的 Content-Type。
func validateResourceFile(filename string, size int64, head []byte, limits cos.Limits) (ext, mimeType string, err error) {
	ext = strings.ToLower(strings.TrimPrefix(path.Ext(strings.TrimSpace(filename)), "."))
	if ext == "" {
		return "", "", errs.BadRequest("filename must include an allowed extension")
	}
	fileType, isAllowed := resourceFileTypes[ext]
	if !isAllowed {
		return "", "", errs.BadRequest("file type is not allowed")
	}
	if size <= 0 {
		return "", "", errs.BadRequest("file is empty")
	}
	if size > maxBytesForExtension(ext, limits) {
		return "", "", errs.BadRequest("file exceeds size limit")
	}
	contentFormat, detectedMimeType := detectContentFormat(head)
	if !slices.Contains(fileType.contentFormats, contentFormat) {
		return "", "", errs.BadRequest("file content does not match extension")
	}
	if fileType.mimeType == "" {
		return ext, detectedMimeType, nil
	}
	return ext, fileType.mimeType, nil
}

// downloadFileName 下载时用的文件名。显示名可以随便改，丢了扩展名就补回来，不然下载后打不开。
func downloadFileName(row *CourseResource) string {
	suffix := "." + row.FileExtension
	if strings.HasSuffix(strings.ToLower(row.DisplayName), strings.ToLower(suffix)) {
		return row.DisplayName
	}
	return row.DisplayName + suffix
}

func previewKindForResource(row *CourseResource) string {
	ext := strings.ToLower(row.FileExtension)
	switch ext {
	case "pdf":
		return "pdf"
	case "png", "jpg", "jpeg", "gif", "webp":
		return "image"
	case "ppt", "pptx", "doc", "docx", "xls", "xlsx":
		return "office"
	default:
		return "unsupported"
	}
}

func initialPreviewStatus(ext string) string {
	switch previewKindForResource(&CourseResource{FileExtension: ext}) {
	case "pdf", "image":
		return ResourcePreviewReady
	default:
		return ResourcePreviewUnsupported
	}
}
