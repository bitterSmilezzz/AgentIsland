package tokens

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// GW-08「本地合计里不许混进网关配额」的源码边界守卫。
//
// 网关报的余额/额度是别人给的数，只做展示（连接页那一行），永远不并进本地
// token/费用合计：两条来源相加会得到一个既不是本机用量、也不是对端账目的数，
// 比少算更糟，因为它看起来是准的。
//
// 为什么扫源码而不是做行为断言：今天没有「把配额加进合计」的代码路径，行为
// 断言恒真。要挡的是将来有人顺手加上，所以查聚合链路的引用面；并带正例控制，
// 证明扫描器本身抓得到引用。
//
// 与 gw08.notdouble（本机采集不读网关账本）互补：那条管「账本不进采集」，这条
// 管「配额不进聚合」。

var quotaLeakNeedles = []string{"QuotaConfig", "BalancePath", "balance_path", "quota_url", "connections.Quota"}

// aggregationQuotaLeaks scans the given sources for gateway-quota references.
func aggregationQuotaLeaks(sources [][2]string) []string {
	var leaks []string
	for _, src := range sources {
		for _, needle := range quotaLeakNeedles {
			if strings.Contains(src[1], needle) {
				leaks = append(leaks, src[0]+":"+needle)
			}
		}
	}
	return leaks
}

// aggregationModules are the local aggregation files relative to this package dir.
// They must never reference the gateway's quota/balance types.
var aggregationModules = []string{
	"agent_report.go", "collector.go", "context.go", "database.go", "database_rows.go", "database_types.go", "monitor.go", "report.go", "series.go", "usage.go",
	"../report/report.go",
	"../cost/cost.go",
	"../forecast/forecast.go",
}

// theScannerFindsAPlantedReference: a broken scanner that always returns empty
// would make the real-source assertion below vacuously green.
func TestQuotaLeakScannerFindsAPlantedReference(t *testing.T) {
	planted := [][2]string{{"fixture-leaf.go", "q := connections.QuotaConfig{Endpoint: \"x\"}"}}
	leaks := aggregationQuotaLeaks(planted)
	found := false
	for _, l := range leaks {
		if l == "fixture-leaf.go:QuotaConfig" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the scanner must find a planted quota reference, got %v", leaks)
	}
	if got := aggregationQuotaLeaks([][2]string{{"clean.go", "func f() {}"}}); len(got) != 0 {
		t.Fatalf("a clean source must yield no leaks, got %v", got)
	}
}

// theGuardListIsComplete: the guard must not silently shrink. Every non-test
// Go source under tokens/, report/, cost/ and forecast/ is a local aggregation
// file and must be in the list — removing a module from the list is otherwise
// invisible (the scan simply never reads it).
func TestQuotaLeakGuardCoversEveryAggregationModule(t *testing.T) {
	listed := map[string]bool{}
	for _, name := range aggregationModules {
		listed[name] = true
	}
	dirs := []string{".", "../report", "../cost", "../forecast"}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("reading %s: %v", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			name := compact(filepath.Join(dir, e.Name()))
			if !listed[name] {
				t.Errorf("aggregation module %s is not covered by the quota-leak guard", name)
			}
		}
	}
}

func compact(path string) string {
	path = filepath.ToSlash(path)
	path = strings.TrimPrefix(path, "./")
	return path
}

// theLocalLedgerNeverAddsGatewayQuotaIntoItsTotals: the live guard.
func TestLocalAggregationNeverReferencesGatewayQuota(t *testing.T) {
	var sources [][2]string
	for _, name := range aggregationModules {
		data, err := os.ReadFile(filepath.Join(".", name))
		if err != nil {
			t.Fatalf("an aggregation module disappeared from the guard (%s): %v", name, err)
		}
		sources = append(sources, [2]string{name, string(data)})
	}
	if leaks := aggregationQuotaLeaks(sources); len(leaks) != 0 {
		t.Fatalf("聚合链路引用了网关配额，两条来源会被相加: %v", leaks)
	}
}
