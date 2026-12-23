package cos

import (
	"mime"
	"strings"
	"testing"
)

func TestBuildContentDispositionKeepsChineseName(t *testing.T) {
	for _, filename := range []string{"第一章 讲义.pdf", "a+b (1)'s 100%.pdf", "plain.pdf"} {
		header := buildContentDisposition("attachment", filename)
		if strings.ContainsFunc(header, isNonASCII) {
			t.Errorf("header has non-ASCII: %q", header)
		}
		// 标准库按 filename* 优先解析，和浏览器一致；老式 filename 单独去掉后再验证
		_, encoded, _ := strings.Cut(header, "; filename*=")
		kind, params, err := mime.ParseMediaType("attachment; filename*=" + encoded)
		if err != nil || kind != "attachment" || params["filename"] != filename {
			t.Errorf("%q -> %q, parsed %v err %v", filename, header, params, err)
		}
	}
}

func TestBuildContentDispositionBlocksHeaderInjection(t *testing.T) {
	header := buildContentDisposition("inline", "a\"; x=\"\r\nSet-Cookie: b.pdf")
	if strings.ContainsAny(header, "\r\n") || strings.Count(header, `"`) != 2 {
		t.Errorf("header = %q", header)
	}
}

func isNonASCII(char rune) bool { return char > 0x7e }
