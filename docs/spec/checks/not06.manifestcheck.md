# not06.manifestcheck 的判据与取舍

NOT-06 的「清单资产名与端点一致」此前**没有可核对的对象**：`go-core/update` 的包注释写明网络更新器未移植，`NoUpdaterReason` 直接报「更新服务未接入本构建」，而全仓也没有任何清单产物。

Rust 时代真出过事 —— 发布脚本把清单改名再上传，端点写死 `latest.json`，于是自动更新在第一次发版就静默失效，直到两个多月后才被发现。**这类失效不报错、不告警。**

## 方案 B：只做清单核对

按 `docs/spec/待决项对照.md` 第五节的方案 B（只做清单核对，不做下载与安装）落地：

- `manifest.go` 定义 Go 版清单 schema（`version / endpoint / platforms[platform,arch,name,sha256,size_bytes]`）；
- 端点必须以 `latest.json` 结尾（尾斜杠视为同一 URL）；
- 资产名必须是裸文件名；
- 摘要必须 64 位小写 sha256，大小必须为正；
- 平台行不得重复，解析时拒绝未知字段与尾部内容。

`manifest_assets.go` 的 `VerifyManifestAssets` 在实际产物目录上逐条核对存在性、大小、摘录一致，并报出清单未列的分发产物与两行抢占同一文件。

`cmd/manifest-check` 提供 `write` / `verify` 两个子命令，`write` 从文件本身算出大小与摘要（清单不可能与产物不一致），已存在清单时拒绝覆盖。

`package-dist.sh` 在原有四步后加第五步：按本次产出的两个资产写清单并立刻回读核对。

三十处（含测试内端到端）变异各自被具体用例名拒绝。

## 范围与代价

方案 B **不实现**下载、签名校验、原子替换与重启，更新器本身仍不可用（`NoUpdaterReason` 不变）。

清单里没有签名字段，因为本构建没有签名密钥 —— 写一个空字段等于假装验过。清单里的 sha256 只能防「改了文件忘了改清单」，**不能防篡改**。

## 边界

只在本机 macOS 实跑；清单端点的真实 URL 由 `AGENTISLAND_UPDATE_ENDPOINT` 覆盖，默认指向本仓 `releases/latest/download/latest.json`，**未联网验证过该端点真的会返回它**。

## 条目的键两半都必须有（2026-12-13 补）

`ManifestAsset` 由 `(platform, arch)` 定位，而 `Validate` 对 `arch` 的约束此前只有「非空」这一处和「不重复」。把 `arch == ""` 从条件里删掉后，`update` 与 `manifest-check` 两个包**仍全绿** —— 一个谁都无法选中的条目照样合法。

补 `TestManifestRequiresBothHalvesOfTheAssetKey`（完整键通过、缺任一半被拒）；变异命中该用例。

## DMG 用 arch="arm64-dmg" 表达（同上）

`ManifestAsset` **没有 format 字段**，arch 串是唯一能放打包格式的地方。所以 `package-dist.sh` 实际发布的形态就是 `darwin/arm64` 与 `darwin/arm64-dmg` 两条同平台不同 arch 的行。

`TestThePublishedManifestCarriesTheDmgUnderAnArchSuffix` 钉住这个形状必须继续合法，并记下「同平台靠 arch 分开」—— 把键改成只比 platform 会让两条不同产物报成重复（变异命中该用例）。

这个用例**不是替更新器选产物**（本体未接入、也没有选择函数），只是让这个已被固化的形状变化时可见。
