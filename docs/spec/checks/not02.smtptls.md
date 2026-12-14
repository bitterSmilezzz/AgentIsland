# not02.smtptls 的判据与取舍

NOT-02 的 465 隐式 TLS 与无响应超时：走**生产路径** `go-core/remote/send.go` 的 `smtpTransport`，不再是 Python 镜像的明文会话。覆盖 TLS、超时与回执状态。

## 生产构造器的三条锚

`TestSMTPProductionTransportKeepsTheAnchoredSettings`：生产构造器的三条锚 —— `roots` 为 nil 即系统信任根、`timeout` 等于 `deliveryTimeout`、`deliveryTimeout` 本身是 10s。

夹具自带 roots 与预算。**若不直接断言构造器，生产侧改成自造信任根或永不超时仍然全绿。**

## 声明断言

`TestSMTPTransportDeclaresVersionAndVerification`：`tlsConfig` 的 `MinVersion` 是 TLS 1.2、`ServerName` 是配置的 host、`InsecureSkipVerify` 为假且 `RootCAs` 就是 `transport.roots`。

## 过期版本

`TestSMTPRefusesAServerThatOnlyOffersObsoleteVersions`：只提供 TLS 1.0/1.1 的服务端被客户端在**握手阶段**拒绝（实测服务端回报 client offered only unsupported versions），结果是连接阶段失败而不是被受理。

## 隐式 TLS 与主机名

- `TestSMTPImplicitTLS`：回环随机端口上真正完成 TLS 握手、SNI 为配置 host、`AUTH PLAIN`、`MAIL`、`RCPT`、`DATA` 并读回 250；服务端断言收到的正文含预期正文。
- `TestSMTPRejectsWrongCertificateName`：证书主机名不匹配时在 SMTP 之前就以「SMTP 连接失败」拒绝，服务端握手失败。

## 无响应超时

`TestSMTPReturnsRetryableFailureWhenServerStopsResponding`：RCPT 后静默的服务端让客户端按自己的截止时间返回可重试的「SMTP 收件人失败」；同时断言耗时 **≥ 预算**（截止真的生效）且 **≤ 2s**（低于夹具 4s 看门狗，证明是客户端预算而不是服务端断开）。

## 拒绝判定

`TestSMTPRejectionKeepsRecipientAndContentVerdictsDistinct` 对比 RCPT 550 与 DATA 554，并核对生产通知历史。两个拒绝都只尝试一次，只有 RCPT 永久拒绝记为同步退信。

`TestSMTPRetryRequiresAnExplicitRefusalAfterData` 由 TLS 服务端读完整正文后断开，或明确返回 451。前者只收到一次正文且历史无受理确认，后者允许重试后受理。隔离把阶段判据移到发信人或撤掉不明回执的重试守卫，分别触发退信状态和收到两份正文的断言。

## 变异验证

变异 **4/4** 在隔离副本中被拒：

- `MinVersion` 降到 1.0 → 声明断言与过期版本用例同时红（后者实测握手成功并进入会话建立）；
- 构造器改为 `x509.NewCertPool()` → 信任根断言红；
- 读截止改成 `time.Time{}` → 超时用例在 4.00s 红并指出看门狗先于预算；
- `tlsConfig` 加 `InsecureSkipVerify` → 声明断言与错证书名用例同时红。

编译失败与零用例的试作已弃用，不计入。

## 范围

只证明生产 Go 协议路径与合成证书的隐式 TLS、主机名校验、最低版本与无响应超时。**合成证书仅在测试内作为信任根。**

没有向真实邮箱发信，没有用真实凭据，没有运行 STARTTLS 或自签证书配置（ADR 0005 只走 465），**也不证明送达** —— 送达仍是未做项。
