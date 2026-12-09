package tokens

import "testing"

// GW-08 矩阵里挂着「input/cache/reasoning 来源差分」。净口径公式有两支，夹具只喂过其中一支的一半：
// `usage.json` 的三行 cache 都小于 input（300<1000、500<1200、200<900），
// 所以「cache 读大于输入」这种真实形状一次都没进过判据。
//
// 两支口径不同，这是来源差分本身：
//
//   - Claude 报的是**增量口径**（input 不含缓存部分），所以净用量 = input + cacheWrite + output，**不减 cache read**；
//   - Codex 与 Responses 报的是**总量口径**，净用量 = input - cacheRead + output。
//
// 要钉的不是「钳位怎么写」——把 maxInt/minInt 换成别的写法结果相同，那是等同变异、测不出差别；
// 要钉的是两件事：两个口径各自算对，且缓存读数异常时一次真实请求不被记成零用量。
func TestNetUsageKeepsTheTwoSourceConventionsApart(t *testing.T) {
	rows := []struct {
		name string
		line string
		want int64
	}{
		// 总量口径：整数界内要求减掉缓存读。
		{"codex within", `{"type":"token_usage_record","timestamp":"2026-06-15T02:01:00.000Z","payload":{"response_id":"resp_n","usage":{"input_tokens":1000,"cached_input_tokens":500,"output_tokens":100}}}`, 1000 - 500 + 100},
		{"responses within", `{"timestamp":"2026-06-15T02:02:00.000Z","requestId":"req_n","model":{"modelId":"zcode-pro"},"response":{"usage":{"inputTokens":900,"outputTokens":80,"cacheReadTokens":200}}}`, 900 - 200 + 80},
		// 总量口径 + 缓存读数大于输入：输入侧贡献 0，输出照常计入。
		{"codex oversized", `{"type":"token_usage_record","timestamp":"2026-06-15T02:01:00.000Z","payload":{"response_id":"resp_c","usage":{"input_tokens":100,"cached_input_tokens":500,"output_tokens":40}}}`, 40},
		{"responses oversized", `{"timestamp":"2026-06-15T02:02:00.000Z","requestId":"req_c","model":{"modelId":"zcode-pro"},"response":{"usage":{"inputTokens":60,"outputTokens":20,"cacheReadTokens":700}}}`, 20},
		// Claude 报道量已经扣过缓存，所以缓存字段不该再减一次。
		{"claude additive", `{"timestamp":"2026-06-15T02:00:00.000Z","message":{"id":"msg_c","model":"claude-sonnet-4-20250514","usage":{"input_tokens":50,"output_tokens":10,"cache_read_input_tokens":900}}}`, 50 + 10},
		// 而缓存写入要**加上**：它也是这次请求真的产生的用量。
		{"claude cache write", `{"timestamp":"2026-06-15T02:00:00.000Z","message":{"id":"msg_w","model":"claude-sonnet-4-20250514","usage":{"input_tokens":400,"output_tokens":100,"cache_creation_input_tokens":250}}}`, 400 + 250 + 100},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			parsed, ok := ParseUsageLine(row.line, 0)
			if !ok {
				t.Fatalf("%s: the line must parse", row.name)
			}
			if parsed.Tokens != row.want {
				t.Fatalf("%s: want %d tokens, got %d", row.name, row.want, parsed.Tokens)
			}
			if parsed.Tokens <= 0 {
				t.Fatalf("%s: an anomalous cache read must not erase the request", row.name)
			}
		})
	}
}
