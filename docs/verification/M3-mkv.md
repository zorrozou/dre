# FC04n　Matroska 和 WebM 的连续恢复

## 如何选择

`--driver mkv` 对应 F026。用 `--check-stream mkv` 复核文件系统交付对象内的压缩前逻辑内容。两处都以 EBML 文件头为起点。支持 Matroska 和 WebM 两种文档类型。雕刻的产物保留完整容器字节。逻辑检查只登记观察到的范围、原因和等级。

[读入](../../internal/validate/binary/ebml.go)按 [RFC 8794](https://www.rfc-editor.org/rfc/rfc8794.html) 和 [RFC 9559](https://www.rfc-editor.org/rfc/rfc9559.html) 解析 ID、长度与相对位置。[分段检查](../../internal/validate/binary/matroska.go)与[媒体块检查](../../internal/validate/binary/mkv_media.go)共用输入范围、读取预算和原有分片授权。另见 [WebM 封装说明](https://www.webmproject.org/docs/container/)。

- 有限长度的 Segment 给出精确物理边界。逐一核对顶层子项、已有的 SeekHead 目标、Info、Tracks 和 Cluster，按内容核对 TrackNumber、TrackUID、类型、编码名与媒体块引用。须有时间戳、可定位的轨道和至少一个媒体块。遇到内嵌签名仍按原有嵌套策略处理，不提前结束外层。
- 支持 SimpleBlock 和含 Block 的 BlockGroup。区分无分组、定长、Xiph 及 EBML 四种帧长表达。按块内实际余量校验，EBML 的后续长度按带偏移的有符号差值累计。遇到首子项 CRC-32 时，在解析到的父范围内复核，校验值按小端存储。可确定边界的结果最高为 `structured`。未解码媒体，未证明可播放或属于某个历史版本。
- 有限 Segment 内的未知长度 Cluster 以同级元素或 Segment 结束位置为界。未知长度的 Segment 或末尾截断时，最多标出已定界的最后一个 Cluster 之前及该簇本身。需要 `--allow-partial` 才能交付片段。末簇与外层都无明确终点时不认定末簇完整。
- 头部最多 4096 字节正文，每个候选最多 1048576 个元素，顶层元素及索引目标各至多 65536，轨道数至多 4096。限制 Xiph 长度表。数据缺口按授权输出逻辑片段，原件摘要条件不允许借用片段。结构损坏、父范围越界或已校验的 CRC 不符时不报整件。
- 当前需要单一 Info 与 Tracks 且位于首个 Cluster 前。多段链接、先写媒体后靠索引定位轨道、未知压缩编码的可播放性、附件内部和所有嵌套标签的语义、未知物理碎片重组均未验收。不解析媒体负载来推断缺失帧。

## 2026-12-28 指定 Linux amd64 实验服务器

[用例](../../test/matroska.py)按单件长度、起点、等级和 SHA-256 逐项核对，布局分别为扇区对齐、错位及紧邻。每种布局重复使用同批对象。

| 来源 | 对象 | 字节 | 每种布局的精确交付 |
| --- | ---: | ---: | ---: |
| 构造样本，含 8 字节长度、131072 字节数据帧、两轨、分组、嵌套校验和字幕 | 18 | 137639 | 18 |
| mkvmerge 97.0 独立生成的 4 个 Matroska 和 2 个 WebM | 6 | 227442 | 6 |

独立对照使用单声道与双声道合成静音、字幕文本和 opusenc 0.2 产生的 Opus 流。用 mkvinfo 遍历，mkvmerge 列轨，另用 mkvextract 导出四份 PCM 轨道并逐字节核对。测试辅助工具不进入 DRE 发行物。

- 两组各用旧程序的默认配置和 5 档块长对照。对齐和错位均未得到同长同摘要的旧产物。初次试验的短镜像在 65536 字节块长下被旧程序拒绝。独立把输入改到 65535 与 65536 字节后复现了这个条件。正式对照用包含大帧的组保留全部 6 档配置。不能把拒绝运行计入漏报。
- 53 组不合法或不完整结构与 6 层局部 CRC 修改均未交付。检查 4 MiB 交界、读窗口、记录长度、分段截断、同级簇、时间戳、轨道复用、帧长、父子尺寸、索引位置、目录约束、内外两份与仅取外层。无校验媒体负载改变后结构仍可成立，按原件摘要筛选时拒绝。缺 5 字节时按前后两个区间核对。
- 4 成员条带中的 70 个容器共 15785 字节，第 64 个候选后退出，续跑和再次续跑与完整运行一致。[逻辑流检查](../../test/streams.py)用 15 类共 222 份原件，裸盘与 SquashFS 文件内的边界和等级相同，外层交付一份。另跑 20 万次 [Go 变异检查](../../internal/validate/binary/matroska_test.go)。

```sh
DRE_REMOTE_LAB=1 DRE_MKVTOOLS=1 python3 test/matroska.py "$DRE" "$BASELINE"
go test ./internal/validate/binary -run Matroska -fuzz '^FuzzMatroska$' -fuzztime=200000x -parallel 4
```

未设置 `DRE_MKVTOOLS` 时仍执行仓库内构造组。四成员进程退出对照另需 `DRE_RESTART_TEST` 指向同一份源码构建的测试入口。
