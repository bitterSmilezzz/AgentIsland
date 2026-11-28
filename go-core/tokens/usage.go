package tokens

import (
	"encoding/json"
	"strconv"
	"strings"

	"agentisland.local/core/cost"
)

type UsageLine struct {
	ID            *string      `json:"id"`
	Context       *ContextFact `json:"-"`
	CrossFile     bool         `json:"crossFile"`
	Tokens        int64        `json:"tokens"`
	Cost          float64      `json:"cost"`
	CostEstimated bool         `json:"costEstimated"`
	Model         string       `json:"model"`
	TSMS          int64        `json:"tsMs"`
	Revisable     bool         `json:"revisable"`
}

func number(value any) int64 {
	switch typed := value.(type) {
	case float64:
		return int64(typed)
	case json.Number:
		parsed, _ := typed.Int64()
		return parsed
	}
	return 0
}

func usageNumber(usage map[string]any, keys ...string) int64 {
	result := int64(0)
	for _, key := range keys {
		if value := number(usage[key]); value > result {
			result = value
		}
	}
	return result
}

func shortModelName(model *string) string {
	if model == nil || *model == "" {
		return "unknown"
	}
	name := *model
	if index := strings.LastIndex(name, "/"); index >= 0 {
		name = name[index+1:]
	}
	return name
}

func daysFromCivil(year, month, day int64) int64 {
	if month <= 2 {
		year--
	}
	era := year
	if year >= 0 {
		era = year / 400
	} else {
		era = (year - 399) / 400
	}
	yoe := year - era*400
	mp := (month + 9) % 12
	doy := (153*mp+2)/5 + day - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}

func ParseISOMillis(text string) *int64 {
	trimmed := strings.TrimSuffix(strings.TrimSuffix(text, "Z"), "+00:00")
	date, clock, ok := strings.Cut(trimmed, "T")
	if !ok {
		return nil
	}
	parts := strings.Split(date, "-")
	if len(parts) != 3 {
		return nil
	}
	year, err1 := strconv.ParseInt(parts[0], 10, 64)
	month, err2 := strconv.ParseInt(parts[1], 10, 64)
	day, err3 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return nil
	}
	if dot := strings.Index(clock, "."); dot >= 0 {
		clock = clock[:dot]
	}
	pieces := strings.Split(clock, ":")
	if len(pieces) < 2 {
		return nil
	}
	hour, err4 := strconv.ParseInt(pieces[0], 10, 64)
	minute, err5 := strconv.ParseInt(pieces[1], 10, 64)
	if err4 != nil || err5 != nil {
		return nil
	}
	second := int64(0)
	if len(pieces) > 2 {
		second, _ = strconv.ParseInt(pieces[2], 10, 64)
	}
	value := daysFromCivil(year, month, day)*86_400_000 + hour*3_600_000 + minute*60_000 + second*1_000
	return &value
}

// ParseUsageLine mirrors the three JSONL usage dialects the Rust monitor reads:
// Claude messages, Codex token_usage_record and ZCode rollout responses.
func ParseUsageLine(line string, nowMS int64) (UsageLine, bool) {
	if !strings.Contains(line, "\"usage\"") && !strings.Contains(line, "\"providerData\"") {
		return UsageLine{}, false
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(line), &doc); err != nil {
		return UsageLine{}, false
	}
	var usage map[string]any
	var model *string
	cachedKey := ""
	freshInput := false
	revisable := true
	crossFile := false
	var id *string
	if message, ok := doc["message"].(map[string]any); ok {
		usage, _ = message["usage"].(map[string]any)
		if usage == nil {
			return UsageLine{}, false
		}
		if value, ok := message["model"].(string); ok {
			model = &value
		}
		if value, ok := message["id"].(string); ok {
			id = &value
		} else if value, ok := doc["id"].(string); ok {
			id = &value
		} else if value, ok := doc["uuid"].(string); ok {
			id = &value
		}
		cachedKey = "cache_read_input_tokens"
		freshInput = true
	} else if kind, _ := doc["type"].(string); kind == "token_usage_record" {
		payload, ok := doc["payload"].(map[string]any)
		if !ok {
			return UsageLine{}, false
		}
		usage, _ = payload["usage"].(map[string]any)
		if usage == nil {
			return UsageLine{}, false
		}
		if value, ok := payload["response_id"].(string); ok {
			id = &value
		}
		cachedKey = "cached_input_tokens"
		revisable = false
		crossFile = true
	} else if response, ok := doc["response"].(map[string]any); ok {
		usage, _ = response["usage"].(map[string]any)
		if usage == nil {
			return UsageLine{}, false
		}
		if modelDoc, ok := doc["model"].(map[string]any); ok {
			if value, ok := modelDoc["modelId"].(string); ok {
				model = &value
			}
		}
		if value, ok := doc["requestId"].(string); ok {
			id = &value
		} else if value, ok := response["responseId"].(string); ok {
			id = &value
		}
		cachedKey = "cacheReadTokens"
		revisable = false
	} else {
		return UsageLine{}, false
	}
	input := usageNumber(usage, "input_tokens", "inputTokens")
	output := usageNumber(usage, "output_tokens", "outputTokens")
	cached := usageNumber(usage, cachedKey)
	cacheWrite := int64(0)
	if freshInput {
		if creation, ok := usage["cache_creation"].(map[string]any); ok {
			cacheWrite = maxInt(number(creation["ephemeral_5m_input_tokens"]), number(creation["ephemeral_1h_input_tokens"]))
		}
		cacheWrite = maxInt(usageNumber(usage, "cache_creation_input_tokens"), cacheWrite)
	}
	net := int64(0)
	if freshInput {
		net = maxInt(input, 0) + cacheWrite + maxInt(output, 0)
	} else {
		net = maxInt(input-minInt(maxInt(cached, 0), maxInt(input, 0)), 0) + maxInt(output, 0)
	}
	if net <= 0 {
		return UsageLine{}, false
	}
	modelName := shortModelName(model)
	costValue := 0.0
	if model != nil {
		if estimate := cost.EstimateCost(*model, net); estimate != nil {
			costValue = *estimate
		}
	}
	timestamp := nowMS
	if value, ok := doc["timestamp"].(string); ok {
		if parsed := ParseISOMillis(value); parsed != nil {
			timestamp = *parsed
		}
	} else if value, ok := doc["completedAt"].(string); ok {
		if parsed := ParseISOMillis(value); parsed != nil {
			timestamp = *parsed
		}
	}
	return UsageLine{ID: id, CrossFile: crossFile, Tokens: net, Cost: costValue, CostEstimated: costValue > 0, Model: modelName, TSMS: timestamp, Revisable: revisable}, true
}

func maxInt(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
