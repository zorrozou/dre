# FC06d　Elasticsearch 事务日志的可验证前缀

`--driver translog` 显式检查 v3 日志。`--check-stream translog` 在获准的文件内容里作相同判断，不另交付正文。默认扫描组合不变。规则和 CLI 都是纯 Go，Java 仅在隔离测试中生成独立原件。

## 如何解读结果

- 核对 [v3 文件头](https://raw.githubusercontent.com/elastic/elasticsearch/v8.17.0/server/src/main/java/org/elasticsearch/index/translog/TranslogHeader.java) 的 Lucene 编码名、版本、标识长度、主分片任期和头部 CRC32。标识限定可打印的非空 ASCII，最多 1024 字节。该限制是本工具的支持范围。
- 依照 [Elasticsearch 8.17.0 操作记录](https://raw.githubusercontent.com/elastic/elasticsearch/v8.17.0/server/src/main/java/org/elasticsearch/index/translog/Translog.java) 核对大端长度、类型、可变长字段、序列号、每条记录的任期上界、字段边界和 [CRC32](https://raw.githubusercontent.com/elastic/elasticsearch/v8.17.0/server/src/main/java/org/elasticsearch/index/translog/BufferedChecksumStreamInput.java)。支持旧创建与索引记录的格式 9 到 11、删除记录的格式 5 到 7 和空操作。字符串按 [StreamOutput](https://github.com/elastic/elasticsearch/blob/v8.17.0/server/src/main/java/org/elasticsearch/common/io/stream/StreamOutput.java) 写入的 UTF-16 单元个数解析，逐单元检查所需字节，不把表情符号误算成一个单元。单个文字字段最多检查 1048576 个单元，每个日志最多检查 262144 条操作。文档内容只给校验器读取，按已核长度略过。程序既不执行文档也不把 ID、路由和原文写入报告。
- 只返回日志头及其后的整条连续操作。遇到校验不符、坏长度、未知操作、缺口、授权终点或上限即停。缺少第一条完整操作时不交付。其余均为 `partial`，需要 `--allow-partial`。限定目录或要求完整文件摘要时不交付。有效前缀的大小并不能确认原日志结尾。
- 当前未关联独立的 [checkpoint](https://raw.githubusercontent.com/elastic/elasticsearch/v8.17.0/server/src/main/java/org/elasticsearch/index/translog/Checkpoint.java) 与分片身份。即使字节全对，也无法据此判断持久化终点、重放顺序、已提交事务或数据库可用性。没有把任意连续的旧线索提升为有效日志。仅按旧标记分块的入口另见 [FC06e](FC06-hint.md)。

## 已验证的范围

|隔离样本|核对结果|
|---|---|
|Java 官方写入与回读|7 份日志共 918 条操作、343310 字节。包含中文、表情、带路由与无路由、跨窗口大记录。6 份常规格式，1 份用 8.17.0 的 7.17 传输兼容模式生成，未启动 7.17 实例|
|独立 Python 写入|21 份日志共 1107 条操作、695560 字节，覆盖不同字段版本、空理由与长序列|
|三种布局|两组输入在 4096 字节对齐、错位和无间隔排列时均完整保留每份原件的字节，仍标为片段。对照起点、长度、记录数、分级和回执对应的 SHA-256|
|旧入口|同一批 7 份官方原件，旧通用雕刻程序六组配置、两种布局均未交付同长同摘要原件。DRE 同时选择 Lucene 与 translog 时，无重复交付|
|异常与不完整|44 组结构或校验异常、6 组头部或首条记录缺失、32 组断点变体。记录长度字段、记录正文及记录校验尾部各有对照，包含校验值正确但字段不一致的样本。25 万次模糊测试|
|逻辑文件和恢复进度|SquashFS 单文件检查，只有原文件获得交付。79 份相邻日志在第 64 个验证点和发布时退出，恢复后重复运行，逐份核对报告和回执|

## 可复现步骤

在授权的 Linux 实验机使用普通账号、Go、Python、Java 21 和已就绪的测试库。`DRE_ES_JARS` 指向独立测试用的 [七个 JAR 及其固定摘要](../../test/translog-jars.sha256)，依据 [Maven Central 的 8.17.0 依赖描述](https://repo.maven.apache.org/maven2/org/elasticsearch/elasticsearch/8.17.0/elasticsearch-8.17.0.pom)选取。校验脚本仅复制清单中的库，不联网安装包。旧程序用于对照，不能替换其已登记的版本。

```sh
sh scripts/verify-translog.sh "$bin" "$OLD"
DRE_RESTART_TEST="$worker" python3 test/translogs.py "$bin"
go test -run '^$' -fuzz '^FuzzTranslog$' -fuzztime=250000x ./internal/validate/binary
```

[Java 测试写入器](../../test/TranslogFixtures.java)用真实序列化库生成并回读日志，Python 再核对固定摘要。[独立字段与异常对照](../../test/translogs.py)仅使用无敏感内容的自建数据。运行时既不需要 JVM，也不连接实际 Elasticsearch 服务。
