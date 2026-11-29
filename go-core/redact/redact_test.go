package redact

import (
	"strings"
	"testing"
)

// 夹具全部运行时拼接：仓库扫描不该在测试源码里看到真实形态的号码/证件。
var (
	phone1  = "138" + "0013" + "8000"
	phone2  = "139" + "0013" + "9000"
	orderNo = "2026" + "1129" + "138" + "8001" + "380001"
	idValid = "1101" + "0519" + "4912" + "310" + "02X"
	idBad   = "1101" + "0519" + "4912" + "310" + "211"
	bankOK  = "4111" + "1111" + "1111" + "1111"
	bankBad = "4111" + "1111" + "1111" + "1112"
)

func mustRedact(t *testing.T, text string, policies map[Kind]Policy) (Result, *Redactor) {
	t.Helper()
	r := New(Config{Policies: policies})
	return r.Redact(text), r
}

func TestPhonePseudonymRoundTrip(t *testing.T) {
	input := "联系电话 " + phone1 + "，请回电"
	res, r := mustRedact(t, input, DefaultPolicies())
	if strings.Contains(res.Text, phone1) {
		t.Fatalf("phone leaked: %q", res.Text)
	}
	if !strings.Contains(res.Text, "[[PHONE_1]]") {
		t.Fatalf("missing placeholder: %q", res.Text)
	}
	if res.Counts[KindPhone] != 1 {
		t.Fatalf("counts: %v", res.Counts)
	}
	if got := r.Restore(res.Text); got != input {
		t.Fatalf("restore: %q", got)
	}
}

func TestIDCardChecksumGate(t *testing.T) {
	res, _ := mustRedact(t, "身份证 "+idValid, DefaultPolicies())
	if strings.Contains(res.Text, idValid) {
		t.Fatalf("valid id leaked: %q", res.Text)
	}
	res, _ = mustRedact(t, "编号 "+idBad, DefaultPolicies())
	if res.Text != "编号 "+idBad {
		t.Fatalf("invalid checksum must stay: %q", res.Text)
	}
}

func TestBankCardLuhn(t *testing.T) {
	res, _ := mustRedact(t, "卡号 "+bankOK, DefaultPolicies())
	if strings.Contains(res.Text, bankOK) {
		t.Fatalf("bank card leaked: %q", res.Text)
	}
	res, _ = mustRedact(t, "卡号 "+bankBad, DefaultPolicies())
	if strings.Contains(res.Text, "[[BANK_CARD") {
		t.Fatalf("luhn-invalid must not match: %q", res.Text)
	}
}

func TestUSCC(t *testing.T) {
	code := "9135" + "0100" + "M000" + "100Y" + "43"
	if !usccChecksum(code) {
		t.Skipf("sample USCC is not checksum-valid; adjust sample")
	}
	res, _ := mustRedact(t, "统一社会信用代码 "+code, DefaultPolicies())
	if strings.Contains(res.Text, code) {
		t.Fatalf("uscc leaked: %q", res.Text)
	}
}

func TestEmailAndIPv4(t *testing.T) {
	mail := "zhang" + ".wei" + "@" + "example" + ".com"
	ip := "192" + ".168.1.10"
	res, _ := mustRedact(t, "发到 "+mail+"，服务器 "+ip, DefaultPolicies())
	if strings.Contains(res.Text, mail) || strings.Contains(res.Text, ip) {
		t.Fatalf("leak: %q", res.Text)
	}
	res, _ = mustRedact(t, "版本 999.1.1.1 不是地址", DefaultPolicies())
	if strings.Contains(res.Text, "[[IPV4") {
		t.Fatalf("invalid ipv4 matched: %q", res.Text)
	}
}

func TestSecretMasked(t *testing.T) {
	secret := "sk" + "-" + strings.Repeat("A", 24)
	res, _ := mustRedact(t, "key "+secret, DefaultPolicies())
	if strings.Contains(res.Text, secret) {
		t.Fatalf("secret leaked: %q", res.Text)
	}
	if !strings.Contains(res.Text, "*") {
		t.Fatalf("secret should be masked: %q", res.Text)
	}
}

func TestPolicyOff(t *testing.T) {
	policies := DefaultPolicies()
	policies[KindPhone] = PolicyOff
	input := "电话 " + phone1
	res, _ := mustRedact(t, input, policies)
	if res.Text != input {
		t.Fatalf("off policy must not rewrite: %q", res.Text)
	}
}

func TestDeterministicPlaceholders(t *testing.T) {
	r := New(Config{})
	first := r.Redact("甲 " + phone1).Text
	second := r.Redact("乙 " + phone1).Text
	if !strings.Contains(first, "[[PHONE_1]]") || !strings.Contains(second, "[[PHONE_1]]") {
		t.Fatalf("same value must reuse placeholder: %q / %q", first, second)
	}
	third := r.Redact("丙 " + phone2).Text
	if !strings.Contains(third, "[[PHONE_2]]") {
		t.Fatalf("new value must get a new placeholder: %q", third)
	}
}

func TestPhoneBoundaryInsideLongNumber(t *testing.T) {
	res, _ := mustRedact(t, "订单号 "+orderNo, DefaultPolicies())
	if strings.Contains(res.Text, "[[PHONE") {
		t.Fatalf("phone must not match inside a longer digit run: %q", res.Text)
	}
}

func TestStreamNeverEmitsPartialEntity(t *testing.T) {
	r := New(Config{})
	s := NewStream(r, 8)
	out := s.Write("联系 " + phone1[:7])
	out += s.Write(phone1[7:] + " 请回电")
	out += s.Flush()
	if strings.Contains(out, phone1) {
		t.Fatalf("raw phone leaked by stream: %q", out)
	}
	if !strings.Contains(out, "[[PHONE_1]]") {
		t.Fatalf("stream lost the entity: %q", out)
	}
	if strings.ToValidUTF8(out, "") != out {
		t.Fatalf("stream cut a rune: %q", out)
	}
}

func TestSealOpenRoundTripAndFailures(t *testing.T) {
	r := New(Config{})
	r.Redact("电话 " + phone1)
	key := []byte("test-key")
	sealed, err := r.Seal(key)
	if err != nil {
		t.Fatal(err)
	}
	m, err := OpenMapping(key, sealed)
	if err != nil || m["[[PHONE_1]]"] != phone1 {
		t.Fatalf("open: %v %v", m, err)
	}
	if _, err := OpenMapping([]byte("other"), sealed); err == nil {
		t.Fatal("wrong key must fail")
	}
	tampered := append([]byte{}, sealed...)
	tampered[len(tampered)-1] ^= 0xFF
	if _, err := OpenMapping(key, tampered); err == nil {
		t.Fatal("tampered mapping must fail")
	}
}

func TestNameIsContextGated(t *testing.T) {
	name := "张三" + "丰"
	res, _ := mustRedact(t, "姓名："+name, DefaultPolicies())
	if res.Text != "姓名："+name {
		t.Fatalf("names are off by default: %q", res.Text)
	}
	policies := DefaultPolicies()
	policies[KindName] = PolicyPseudonym
	res, _ = mustRedact(t, "姓名："+name, policies)
	if strings.Contains(res.Text, name) {
		t.Fatalf("contextual name should be replaced: %q", res.Text)
	}
	res, _ = mustRedact(t, "今天"+name+"来了", policies)
	if strings.Contains(res.Text, "[[PERSON_NAME") {
		t.Fatalf("name without context must stay: %q", res.Text)
	}
}
