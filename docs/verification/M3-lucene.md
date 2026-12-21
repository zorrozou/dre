# VL03a · Lucene 编码、文件边界和整套索引

2026-12-21，指定远端 Linux amd64。DRE `lucene/2` 按 [CodecUtil](https://lucene.apache.org/core/9_12_0/core/org/apache/lucene/codecs/CodecUtil.html) 读取文件头、版本、尾部算法与 CRC32。复测覆盖旧版专用工具、通用雕刻工具、独立协议样本和 Apache Lucene 9.12.0 的真实写入与读取。Java 只用于测试。

## 用户会得到什么

- `codec` 保留原始编码名。`format_header.name_hex` 保留逐字节十六进制，`version` 为有符号的格式版本。空名称、NUL、DEL 和 ASCII 控制字符均能区分。最短完整封装为 25 字节。长度超过 127 或含非 ASCII 字节的名字不作为合法头部。
- `classification=exact` 表示命中精确名称，`extension_hint` 为常用后缀。有 123 项名称、35 种后缀，覆盖早期和新版的词项、倒排、存储字段、复合文件、点、向量及其他组件。只接受明确的版本、大小写和拼法。见[分类实现](../../internal/validate/lucene/classify.go)、[倒排格式](https://lucene.apache.org/core/9_12_0/core/org/apache/lucene/codecs/lucene912/Lucene912PostingsFormat.html)、[向量格式](https://lucene.apache.org/core/9_12_0/core/org/apache/lucene/codecs/lucene99/Lucene99HnswVectorsFormat.html)与[新版格式](https://lucene.apache.org/core/10_4_0/core/org/apache/lucene/codecs/lucene104/package-summary.html)。
- `segments` 另标 `commit-point`。原名中的[提交代次](https://lucene.apache.org/core/9_12_0/core/org/apache/lucene/index/SegmentInfos.html)不能由编码名推回。未识别名称标 `unknown`。两类都回退到 `lucene` 提示，写出沿用安全的候选 ID 和 `.bin`，不会将输入中的控制字符或路径片段用于宿主文件名。
- `verified` 仅说明这一段通过封装校验。文件头、分类和校验结果彼此独立。损坏文件仍可能带有可靠的编码名。多个通过校验的结尾仍按歧义保留，不自动选最长或最短一件。`--outer-only` 可以抑制完整外层里的独立内层交付。`--directory` 不会给雕刻结果添加原目录归属。
- 此前默认驱动拒绝空名和不可打印的合法 ASCII。新分类和协议边界已纳入计划版本。加载不同实现的旧作业需保留原报告并重建扫描计划。

## 历史原件对照

输入为之前留存的合成数据，排除真实用户索引。逐件校验旧清单中的大小、摘要、编码名及版本。旧版通用工具每张镜像执行默认配置和 512、1024、2048、4096、65536 五种块大小，后五组同时放开最小置信度。旧专用工具单独运行。所有工具的输入相同。第一轮发现小于 65536 字节的镜像会被最大块配置拒绝，正式对照统一补齐到 64 KiB 的完整倍数。对齐组按 4096 字节摆放，错位组从偏移 79 开始，每件间隔一个字节。表中用“对齐 / 错位”展示逐字节命中的件数。

| 独立目标 | 件数 | 旧版通用六配置正确并集 | 旧版专用 | DRE |
| --- | ---: | ---: | ---: | ---: |
| 合法协议边界 | 133 | 1 / 0 | 133 / 133 | 133 / 133 |
| 精确分类名称 | 123 | 111 / 3 | 123 / 123 | 123 / 123 |
| 真实索引文件 | 88 | 82 / 0 | 88 / 88 | 88 / 88 |

旧版正确并集全部保留。DRE 额外要求每件的起点、长度、编码、版本及内容与造样记录一致，不能以其他位置的相同内容抵账。123 种名称的后缀与独立期望逐个核对。没有把合成编码名计作应用级格式兼容。

## 用恢复件重建受控索引

[测试代码](../../test/LuceneFixtures.java)通过官方写入器另建普通和复合索引。写 12 篇文档，三次提交，删除一篇。启用向量、位置、词项偏移和其他字段，新样本含之前未覆盖的 3 份 `.pay`。两套原件分别运行对齐和错位两种布局，每种再执行完整恢复和只交付外层。

| 来源 | 普通 / 复合 | 目标字节 | 后缀命中 / 提交点 | 扫到的内层起点 / 另行交付 | 破坏外层后正确拒绝 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 旧项目写入 | 77 / 11 | 31449 | 86 / 2 | 96 / 72 | 88 / 88 |
| 独立新写入 | 80 / 11 | 28537 | 89 / 2 | 99 / 75 | 91 / 91 |

两组原件均逐件恢复。测试程序按已知起点取出**实际交付的字节**，再根据造样记录给它们原文件名。两种摆放、两种输出选择、两类索引共 8 次检查每组。两组 16 次均通过 [CheckIndex](https://lucene.apache.org/core/9_12_0/core/org/apache/lucene/index/CheckIndex.html) 和 DirectoryReader，均有 3 个分段、12 条记录、11 篇可读文档。文件名由测试清单提供，不能推论无目录证据时可自动拼出原始索引。

逐件翻转最后一个校验字节后，两个布局都没有交付任何坏外层。仍完整的 72 和 75 件内层可按自身证据恢复。另以官方 writer 和 reader 往返 133 份协议边界，超长与四种非 ASCII 名被官方拒绝。常规回归还覆盖符号位、相似拼写、附加 NUL、无效字符及最小记录上限。

## 复测方式和未验项

指定 Linux 服务器普通用户执行 `DRE_REMOTE_LAB=1 scripts/verify.sh`，不需要 Java 即可核对基本边界。[扩展测试](../../test/lucene.py)设置 `DRE_LUCENE` 为存放 [lucene-core 9.12.0](https://repo.maven.apache.org/maven2/org/apache/lucene/lucene-core/9.12.0/) 的临时目录，文件名 `core.jar`。脚本先核对固定 SHA-512。Java 21 需含编译模块。对照所用历史原件、旧程序和期望表不随仓库分发。在已获授权、具备对应测试材料的环境，还能给脚本依次提供 DRE、旧合成样本目录、独立期望表、通用旧工具和专用旧工具路径。

未覆盖其他大版本的整套索引读取、从散落碎片自动推断原名与归属、任意物理断裂、无父树重建和生产故障恢复率。`lucene/3` 的读量、上限与多解另见[密集尾标实验](../CRC.md)。逻辑流重建独立验收。
