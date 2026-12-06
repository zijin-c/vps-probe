package probe

import (
	"net/url"
	"strings"
	"testing"
)

// TestAliyunSignRPC 使用阿里云官方签名文档的标准向量校验 PercentEncode 与 HMAC-SHA1 签名。
func TestAliyunSignRPC(t *testing.T) {
	params := map[string]string{
		"Format":           "XML",
		"AccessKeyId":      "testid",
		"Action":           "DescribeRegions",
		"SignatureMethod":  "HMAC-SHA1",
		"SignatureNonce":   "3ee8c1b8-83d3-44af-a94f-4e0ad82fd6cf",
		"Timestamp":        "2016-02-23T12:46:24Z",
		"SignatureVersion": "1.0",
		"Version":          "2014-05-26",
	}
	rawQuery := aliyunSignRPC("GET", params, "testsecret")
	parsed, err := url.ParseQuery(rawQuery)
	if err != nil {
		t.Fatalf("ParseQuery failed: %v", err)
	}
	const wantSig = "OLeaidS1JvxuMvnyHOwuJ+uX5qY="
	if got := parsed.Get("Signature"); got != wantSig {
		t.Fatalf("signature mismatch: got %q, want %q (rawQuery=%s)", got, wantSig, rawQuery)
	}
	if !strings.Contains(rawQuery, "Timestamp=2016-02-23T12%3A46%3A24Z") {
		t.Fatalf("unexpected Timestamp encoding in %s", rawQuery)
	}
}

func TestIsAliyunNonMainlandRegion(t *testing.T) {
	cases := map[string]bool{
		"cn-hongkong":    true,
		"ap-southeast-1": true,
		"us-west-1":      true,
		"eu-central-1":   true,
		"cn-hangzhou":    false,
		"cn-shenzhen":    false,
		"cn-beijing":     false,
		"":               false,
	}
	for region, want := range cases {
		if got := isAliyunNonMainlandRegion(region); got != want {
			t.Errorf("isAliyunNonMainlandRegion(%q) = %v, want %v", region, got, want)
		}
	}
}

func TestParseAliyunAmountAndMask(t *testing.T) {
	if got := parseAliyunAmount("1,234.56"); got != 1234.56 {
		t.Fatalf("got %v, want 1234.56", got)
	}
	if got := parseAliyunAmount(" 99.50 "); got != 99.5 {
		t.Fatalf("got %v, want 99.5", got)
	}
	if got := maskAccessKeyID("LTAI5tABCDEF12345678"); got != "LTAI****5678" {
		t.Fatalf("got %q, want LTAI****5678", got)
	}
	if _, err := parseAliyunTime("2026-12-31T16:00Z"); err != nil {
		t.Fatalf("parseAliyunTime failed: %v", err)
	}
}
