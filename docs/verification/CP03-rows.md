# CP03b　功能与规则逐项记录

[判定方法与限制](CP03-matrix.md) · [首版验收条件](../ACCEPTANCE.md)

## 功能组

链接仅代表相关样本。各组尚需完成最后一列的对照。

| 组 | 目标 | 已有记录 | 待完成的对照 |
| --- | --- | --- | --- |
| E01 | 四种恢复模式 | [部分样本](M3-history.md) | 分别核对四种模式及打开后删除、内联、未写入与分配冲突 |
| E02 | 日志历史 | [部分样本](M3-usage.md) | 对照覆盖、撤销、空提交和保留策略下的同一版本 |
| E03 | 日志变体 | [部分样本](M3-fast-commit.md) | 外部日志和不同格式的只读回放仍需逐路径比较 |
| E04 | 损坏与重建 | [部分样本](M3-prior-orphan.md) | 补齐新旧布局组合、不同占用状态与错误几何 |
| E05 | Lucene 与原始树 | [部分样本](M3-lucene.md) | 编码名实验未覆盖所有树形分片与块长多解 |
| E06 | 导出与续跑 | [部分样本](M4-restart.md) | 裁零副本、指纹去重和扫描状态的旧入口待对照 |
| E07 | 诊断工具 | [部分样本](ET08-directories.md) | 补查 inode 字段、几何、校验诊断和内联目录输出 |
| X01 | 结构化证据 | [部分样本](M2-xfs.md) | 外部日志、反向映射及扩展属性仍需逐证据破坏 |
| X02 | 物理扫描 | [部分样本](CP03-replay.md) | 共享对象有对照，物理扫描及未认领区间未逐项比对 |
| X03 | 历史内容 | [部分样本](M2-xfs.md) | 按版本对照截断前后、复用中段及估计尾部 |
| X04 | 损坏卷与设备 | [部分样本](M3-xfs-truncated.md) | 核对错位、旧卷、实时区与继续读取的退出语义 |
| X05 | 现代 XFS | [部分样本](M3-xfs-v4.md) | 父指针、内部目录和区间交换需要专用对照 |
| X06 | 操作模式 | [部分样本](CP03-replay.md) | 两种旧程序的选择、抢救、上限和续扫未逐参数对齐 |
| F01 | 二进制规则表 | [下表](#规则) | 逐个补正例并验证冲突、伪头、分值和终止条件 |
| F02 | 定界和误报 | [部分样本](M3-boundaries.md) | 追加容器与弱签名的相邻、内嵌、损坏和预算样本 |
| F03 | 文本与业务线索 | [部分样本](M3-lucene.md) | 编码名不代替文本、事务日志与数据库记录的证据 |
| F04 | 原始分片 | [部分样本](FC08-raw.md) | 五档块长和末尾差异有记录，仍需叠加扫描选项 |
| F05 | 扫描控制 | [部分样本](FC08-raw.md) | 范围与块长已抽查，未逐项核对旧参数和并发输出 |
| F06 | 目录重建 | [部分样本](ET08-history.md) | 相邻提交的旧名已核，仍需对照多时点改名、复用和断链 |
| F07 | 另外两仓 | 未单独核对 | 通用内容识别结果不代替 XFS 专用适用范围及逻辑流边界 |
| N01 | 普通文件与目录 | [部分样本](M2-ntfs.md) | 补充删除路径、别名、空文件和分段的组合样本 |
| N02 | 版本与复用 | [部分样本](M3-ntboot.md) | 需同名、多版本、父记录与簇复用联合回放 |
| N03 | 复杂流 | [部分样本](M3-ntlist.md) | 核对属性列表、命名流、稀疏和压缩的联合损坏 |
| N04 | 损坏与降级 | [部分样本](M3-ntboot.md) | 将局部不可读、错位和重建视图按对象逐项记录 |
| B01 | 日常删除与损坏卷 | 未单独核对 | 两款商业工具均待独立盲评 |
| B02 | 分区丢失与重格式化 | 未单独核对 | 两款商业工具均待独立盲评 |
| B03 | 文件雕刻与自定义规则 | 未单独核对 | 两款商业工具均待独立盲评 |
| B04 | 结果筛选与复核 | 未单独核对 | 两款商业工具均待独立盲评 |
| B05 | LVM2 与 Linux MD 重组 | 未单独核对 | 两款商业工具均待独立盲评 |

## 规则

两列旧结果按原件长度和摘要判断。0 是默认配置，A 到 E 是 512、1024、2048、4096、65536 字节档，L 是原有 Lucene 专用程序。短横线表示运行后没有同长同摘要的产物，空白表示未比较。

| 编号 | 登记名称 | DRE 两种布局 | 旧结果对齐 | 旧结果错位 |
| --- | --- | --- | --- | --- |
| F001 | JPEG | 正例通过 | 0ABCD | - |
| F002 | JPEG-EXIF | 正例通过 | 0ABCD | - |
| F003 | JPEG | 正例通过 | 0ABCD | - |
| F004 | PNG | 正例通过 | 0ABCD | - |
| F005 | GIF89a | 正例通过 | 0ABCD | - |
| F006 | GIF87a | 正例通过 | 0ABCD | - |
| F007 | BMP | 正例通过 | 0ABCD | - |
| F008 | WebP | 正例通过 | 0ABCD | - |
| F009 | TIFF-LE | 正例通过 | - | - |
| F010 | TIFF-BE | 正例通过 | - | - |
| F011 | PDF | 正例通过 | - | - |
| F012 | ZIP | 正例通过 | 0ABCD | - |
| F013 | ELF | 正例通过 | 0ABCD | - |
| F014 | PE | 正例通过 | 0ABCD | - |
| F015 | JavaClass | 正例通过 | - | - |
| F016 | MachO-64 | 正例通过 | - | - |
| F017 | MachO-64BE | 正例通过 | - | - |
| F018 | MachO-Fat | 正例通过 | 0ABCD | - |
| F019 | SQLite3 | 正例通过 | 0ABCD | - |
| F020 | WAV | 正例通过 | 0ABCD | - |
| F021 | MP3 | 正例通过 | - | - |
| F022 | MP3-CRC | 正例通过 | - | - |
| F023 | MP3-ID3 | 正例通过 | - | - |
| F024 | FLV | 正例通过 | - | - |
| F025 | OGG | 正例通过 | - | - |
| F026 | Matroska | 正例通过 | - | - |
| F027 | MP4 | 正例通过 | 0ABCD | - |
| F028 | gzip | 正例通过 | - | - |
| F029 | gzip-any | 宽头与标准 gzip 重叠，待单独判定 |  |  |
| F030 | bzip2 | 正例通过 | - | - |
| F031 | bzip2-any | 正例通过 | - | - |
| F032 | xz | 正例通过 | - | - |
| F033 | lz4 | 正例通过 | - | - |
| F034 | zstd | 正例通过 | - | - |
| F035 | lzma | 正例通过 | - | - |
| F036 | lzma-alt | 正例通过 | - | - |
| F037 | zlib | 正例通过 | - | - |
| F038 | zlib-alt1 | 正例通过 | - | - |
| F039 | zlib-alt2 | 正例通过 | - | - |
| F040 | zlib-alt3 | 正例通过 | - | - |
| F041 | lzo1x | 正例通过 | - | - |
| F042 | tar | 正例通过 | - | - |
| F043 | 7z | 正例通过 | - | - |
| F044 | RAR5 | 正例通过 | - | - |
| F045 | RAR4 | 正例通过 | - | - |
| F046 | cpio | 正例通过 | - | - |
| F047 | cpio-newc | 正例通过 | - | - |
| F048 | ISO9660 | 正例通过 | 0ABCD | - |
| F049 | ar | 正例通过 | - | - |
| F050 | Lucene-fdt | 具体签名与优先级待核，编码名另计 |  |  |
| F051 | Lucene-fdt-high | 具体签名与优先级待核，编码名另计 |  |  |
| F052 | Lucene-fdt-zstd | 具体签名与优先级待核，编码名另计 |  |  |
| F053 | Lucene-fdx | 具体签名与优先级待核，编码名另计 |  |  |
| F054 | Lucene-fnm | 具体签名与优先级待核，编码名另计 |  |  |
| F055 | Lucene-si | 具体签名与优先级待核，编码名另计 |  |  |
| F056 | Lucene-cfs | 具体签名与优先级待核，编码名另计 |  |  |
| F057 | Lucene-cfe | 具体签名与优先级待核，编码名另计 |  |  |
| F058 | Lucene-dvm | 具体签名与优先级待核，编码名另计 |  |  |
| F059 | Lucene-tim | 具体签名与优先级待核，编码名另计 |  |  |
| F060 | Lucene-tip | 具体签名与优先级待核，编码名另计 |  |  |
| F061 | Lucene-dvd | 具体签名与优先级待核，编码名另计 |  |  |
| F062 | Lucene-kdd | 具体签名与优先级待核，编码名另计 |  |  |
| F063 | ES-translog | 未运行 |  |  |
| F064 | MySQL-binlog | 未运行 |  |  |
| F065 | Lucene | 正例通过 | 0ABCD | - |
| F066 | SSHKey | 未运行 |  |  |
| F067 | PGPKey | 未运行 |  |  |
| F068 | PEM | 未运行 |  |  |
| F069 | DER | 未运行 |  |  |
| T001 | C/C++ | 文本规则待对照 |  |  |
| T002 | Python | 文本规则待对照 |  |  |
| T003 | Java | 文本规则待对照 |  |  |
| T004 | Go | 文本规则待对照 |  |  |
| T005 | Rust | 文本规则待对照 |  |  |
| T006 | JavaScript | 文本规则待对照 |  |  |
| T007 | TypeScript | 文本规则待对照 |  |  |
| T008 | Shell | 文本规则待对照 |  |  |
| T009 | Ruby | 文本规则待对照 |  |  |
| T010 | PHP | 文本规则待对照 |  |  |
| T011 | Perl | 文本规则待对照 |  |  |
| T012 | Makefile | 文本规则待对照 |  |  |
| T013 | CMake | 文本规则待对照 |  |  |
| T014 | Dockerfile | 文本规则待对照 |  |  |
| T015 | SQL | 文本规则待对照 |  |  |
| T016 | HTML | 文本规则待对照 |  |  |
| T017 | CSS | 文本规则待对照 |  |  |
| T018 | Markdown | 文本规则待对照 |  |  |
| T019 | JSON | 文本规则待对照 |  |  |
| T020 | YAML | 文本规则待对照 |  |  |
| T021 | XML | 文本规则待对照 |  |  |
| T022 | TOML | 文本规则待对照 |  |  |
| T023 | INI | 文本规则待对照 |  |  |
| T024 | dotenv | 文本规则待对照 |  |  |
| T025 | CSV | 文本规则待对照 |  |  |
| T026 | Lua | 文本规则待对照 |  |  |
| T027 | Kotlin | 文本规则待对照 |  |  |
| T028 | Swift | 文本规则待对照 |  |  |
| T029 | Scala | 文本规则待对照 |  |  |
| T030 | Haskell | 文本规则待对照 |  |  |
| T031 | R | 文本规则待对照 |  |  |
| T032 | TeX/LaTeX | 文本规则待对照 |  |  |
| T033 | GraphQL | 文本规则待对照 |  |  |
| X001 | elf | XFS 专项待对照 |  |  |
| X002 | png | XFS 专项待对照 |  |  |
| X003 | jpg | XFS 专项待对照 |  |  |
| X004 | gif | XFS 专项待对照 |  |  |
| X005 | bmp | XFS 专项待对照 |  |  |
| X006 | pdf | XFS 专项待对照 |  |  |
| X007 | zip | XFS 专项待对照 |  |  |
| X008 | gz | XFS 专项待对照 |  |  |
| X009 | bz2 | XFS 专项待对照 |  |  |
| X010 | sqlite | XFS 专项待对照 |  |  |
| X011 | tiff | XFS 专项待对照 |  |  |
| X012 | tiff | XFS 专项待对照 |  |  |
| X013 | riff | XFS 专项待对照 |  |  |
| X014 | 7z | XFS 专项待对照 |  |  |
| X015 | mp4 | XFS 专项待对照 |  |  |
| X016 | mkv | XFS 专项待对照 |  |  |
| X017 | rpm | XFS 专项待对照 |  |  |
| X018 | lucene | XFS 专项待对照 |  |  |
| X019 | innodb | XFS 专项待对照 |  |  |
| X020 | pgwal | XFS 专项待对照 |  |  |
| X021 | pgheap | XFS 专项待对照 |  |  |
| L001 | Lucene90StoredFieldsFastData | 封装样本通过 | 0ABCDL | L |
| L002 | Lucene90StoredFieldsHighData | 封装样本通过 | 0ABCDL | L |
| L003 | Lucene87StoredFieldsFastData | 封装样本通过 | L | L |
| L004 | Lucene87StoredFieldsHighData | 封装样本通过 | L | L |
| L005 | Lucene87StoredFieldsZstandard | 封装样本通过 | L | L |
| L006 | Lucene50StoredFieldsFastData | 封装样本通过 | 0ABCDL | L |
| L007 | Lucene50StoredFieldsHighData | 封装样本通过 | 0ABCDL | L |
| L008 | Lucene50StoredFieldsZstandardData | 封装样本通过 | 0ABCDL | L |
| L009 | Lucene90FieldsIndexIdx | 封装样本通过 | 0ABCDL | L |
| L010 | Lucene85FieldsIndexIdx | 封装样本通过 | 0ABCDL | L |
| L011 | Lucene50StoredFieldsFastIndex | 封装样本通过 | 0ABCDL | L |
| L012 | Lucene50StoredFieldsHighIndex | 封装样本通过 | 0ABCDL | L |
| L013 | Lucene50StoredFieldsZstandardIndex | 封装样本通过 | 0ABCDL | L |
| L014 | Lucene90FieldsIndexMeta | 封装样本通过 | 0ABCDL | L |
| L015 | Lucene85FieldsIndexMeta | 封装样本通过 | 0ABCDL | L |
| L016 | Lucene94FieldInfos | 封装样本通过 | 0ABCDEL | L |
| L017 | Lucene90FieldInfos | 封装样本通过 | 0ABCDL | L |
| L018 | Lucene60FieldInfos | 封装样本通过 | L | L |
| L019 | Lucene50FieldInfos | 封装样本通过 | 0ABCDL | L |
| L020 | Lucene90SegmentInfo | 封装样本通过 | 0ABCDL | L |
| L021 | Lucene86SegmentInfo | 封装样本通过 | L | L |
| L022 | Lucene70SegmentInfo | 封装样本通过 | 0ABCDL | L |
| L023 | Lucene62SegmentInfo | 封装样本通过 | 0ABCDL | L |
| L024 | Lucene50SegmentInfo | 封装样本通过 | 0ABCDL | L |
| L025 | Lucene90LiveDocs | 封装样本通过 | 0ABCDL | L |
| L026 | Lucene50LiveDocs | 封装样本通过 | 0ABCDL | L |
| L027 | Lucene104PostingsWriterDoc | 封装样本通过 | 0ABCDL | L |
| L028 | Lucene104PostingsWriterPos | 封装样本通过 | 0ABCDL | L |
| L029 | Lucene104PostingsWriterPay | 封装样本通过 | 0ABCDL | L |
| L030 | Lucene103PostingsWriterDoc | 封装样本通过 | 0ABCDL | L |
| L031 | Lucene103PostingsWriterPos | 封装样本通过 | 0ABCDL | L |
| L032 | Lucene103PostingsWriterPay | 封装样本通过 | 0ABCDEL | L |
| L033 | Lucene101PostingsWriterDoc | 封装样本通过 | 0ABCDL | L |
| L034 | Lucene101PostingsWriterPos | 封装样本通过 | 0ABCDL | L |
| L035 | Lucene101PostingsWriterPay | 封装样本通过 | 0ABCDL | L |
| L036 | Lucene912PostingsWriterDoc | 封装样本通过 | 0ABCDL | L |
| L037 | Lucene912PostingsWriterPos | 封装样本通过 | 0ABCDL | L |
| L038 | Lucene912PostingsWriterPay | 封装样本通过 | 0ABCDL | L |
| L039 | Lucene99PostingsWriterDoc | 封装样本通过 | 0ABCDL | AL |
| L040 | Lucene99PostingsWriterPos | 封装样本通过 | 0ABCDL | L |
| L041 | Lucene99PostingsWriterPay | 封装样本通过 | 0ABCDL | L |
| L042 | Lucene90PostingsWriterDoc | 封装样本通过 | 0ABCDL | L |
| L043 | Lucene90PostingsWriterPos | 封装样本通过 | 0ABCDL | L |
| L044 | Lucene90PostingsWriterPay | 封装样本通过 | 0ABCDL | L |
| L045 | Lucene84PostingsWriterDoc | 封装样本通过 | 0ABCDL | L |
| L046 | Lucene84PostingsWriterPos | 封装样本通过 | 0ABCDL | L |
| L047 | Lucene84PostingsWriterPay | 封装样本通过 | 0ABCDL | L |
| L048 | Lucene50PostingsWriterDoc | 封装样本通过 | 0ABCDEL | L |
| L049 | Lucene50PostingsWriterPos | 封装样本通过 | 0ABCDL | L |
| L050 | Lucene50PostingsWriterPay | 封装样本通过 | 0ABCDL | L |
| L051 | Lucene104PostingsWriterMeta | 封装样本通过 | 0ABCDL | L |
| L052 | Lucene103PostingsWriterMeta | 封装样本通过 | 0ABCDL | L |
| L053 | Lucene101PostingsWriterMeta | 封装样本通过 | 0ABCDL | L |
| L054 | Lucene912PostingsWriterMeta | 封装样本通过 | 0ABCDL | L |
| L055 | BlockTreeTermsDict | 封装样本通过 | 0ABCDL | L |
| L056 | BlockTreeTermsIndex | 封装样本通过 | 0ABCDL | L |
| L057 | BlockTreeTermsMeta | 封装样本通过 | 0ABCDL | L |
| L058 | Lucene90DocValuesData | 封装样本通过 | L | L |
| L059 | Lucene80DocValuesData | 封装样本通过 | 0ABCDL | L |
| L060 | Lucene70DocValuesData | 封装样本通过 | 0ABCDL | L |
| L061 | Lucene54DocValuesData | 封装样本通过 | 0ABCDL | L |
| L062 | Lucene90DocValuesMetadata | 封装样本通过 | 0ABCDL | L |
| L063 | Lucene80DocValuesMetadata | 封装样本通过 | 0ABCDL | L |
| L064 | Lucene70DocValuesMetadata | 封装样本通过 | 0ABCDEL | L |
| L065 | Lucene54DocValuesMetadata | 封装样本通过 | 0ABCDL | L |
| L066 | Lucene90NormsData | 封装样本通过 | 0ABCDL | L |
| L067 | Lucene80NormsData | 封装样本通过 | 0ABCDL | L |
| L068 | Lucene70NormsData | 封装样本通过 | 0ABCDL | L |
| L069 | Lucene53NormsData | 封装样本通过 | 0ABCDL | L |
| L070 | Lucene90NormsMetadata | 封装样本通过 | 0ABCDL | L |
| L071 | Lucene80NormsMetadata | 封装样本通过 | 0ABCDL | AL |
| L072 | Lucene70NormsMetadata | 封装样本通过 | 0ABCDL | L |
| L073 | Lucene53NormsMetadata | 封装样本通过 | 0ABCDL | L |
| L074 | Lucene60PointsFormatData | 封装样本通过 | 0ABCDL | L |
| L075 | Lucene60PointsFormatMeta | 封装样本通过 | 0ABCDL | L |
| L076 | Lucene90PointsFormatData | 封装样本通过 | 0ABCDL | L |
| L077 | Lucene86PointsFormatData | 封装样本通过 | 0ABCDL | L |
| L078 | Lucene90PointsFormatIndex | 封装样本通过 | 0ABCDL | L |
| L079 | Lucene86PointsFormatIndex | 封装样本通过 | 0ABCDL | ABL |
| L080 | Lucene90PointsFormatMeta | 封装样本通过 | 0ABCDEL | L |
| L081 | Lucene86PointsFormatMeta | 封装样本通过 | 0ABCDL | L |
| L082 | Lucene90TermVectorsData | 封装样本通过 | 0ABCDL | L |
| L083 | Lucene50TermVectorsData | 封装样本通过 | 0ABCDL | L |
| L084 | Lucene90TermVectorsIndexIdx | 封装样本通过 | 0ABCDL | L |
| L085 | Lucene85TermVectorsIndexIdx | 封装样本通过 | 0ABCDL | L |
| L086 | Lucene50TermVectorsIndex | 封装样本通过 | 0ABCDL | L |
| L087 | Lucene90TermVectorsIndexMeta | 封装样本通过 | 0ABCDL | L |
| L088 | Lucene85TermVectorsIndexMeta | 封装样本通过 | 0ABCDL | L |
| L089 | Lucene95HnswVectorsFormatData | 封装样本通过 | 0ABCDL | L |
| L090 | Lucene94HnswVectorsFormatData | 封装样本通过 | 0ABCDL | L |
| L091 | Lucene92HnswVectorsFormatData | 封装样本通过 | 0ABCDL | L |
| L092 | Lucene91HnswVectorsFormatData | 封装样本通过 | 0ABCDL | L |
| L093 | Lucene90HnswVectorsFormatData | 封装样本通过 | 0ABCDL | L |
| L094 | lucene94HnswVectorsFormatData | 封装样本通过 | 0ABCDL | L |
| L095 | lucene92HnswVectorsFormatData | 封装样本通过 | 0ABCDL | L |
| L096 | Lucene99FlatVectorsFormatData | 封装样本通过 | 0ABCDEL | L |
| L097 | Lucene99HnswVectorsFormatIndex | 封装样本通过 | 0ABCDL | L |
| L098 | Lucene95HnswVectorsFormatIndex | 封装样本通过 | 0ABCDL | L |
| L099 | Lucene94HnswVectorsFormatIndex | 封装样本通过 | 0ABCDL | L |
| L100 | Lucene92HnswVectorsFormatIndex | 封装样本通过 | 0ABCDL | L |
| L101 | Lucene91HnswVectorsFormatIndex | 封装样本通过 | 0ABCDL | L |
| L102 | Lucene90HnswVectorsFormatIndex | 封装样本通过 | 0ABCDL | L |
| L103 | lucene94HnswVectorsFormatIndex | 封装样本通过 | 0ABCDL | L |
| L104 | lucene92HnswVectorsFormatIndex | 封装样本通过 | 0ABCDL | L |
| L105 | Lucene99HnswVectorsFormatMeta | 封装样本通过 | 0ABCDL | L |
| L106 | Lucene95HnswVectorsFormatMeta | 封装样本通过 | 0ABCDL | L |
| L107 | Lucene94HnswVectorsFormatMeta | 封装样本通过 | 0ABCDL | L |
| L108 | Lucene92HnswVectorsFormatMeta | 封装样本通过 | 0ABCDL | L |
| L109 | Lucene91HnswVectorsFormatMeta | 封装样本通过 | 0ABCDL | L |
| L110 | Lucene90HnswVectorsFormatMeta | 封装样本通过 | 0ABCDL | L |
| L111 | lucene94HnswVectorsFormatMeta | 封装样本通过 | 0ABCDL | L |
| L112 | lucene92HnswVectorsFormatMeta | 封装样本通过 | 0ABCDEL | L |
| L113 | Lucene99FlatVectorsFormatMeta | 封装样本通过 | 0ABCDL | L |
| L114 | Lucene104ScalarQuantizedVectorsFormatData | 封装样本通过 | L | L |
| L115 | Lucene99ScalarQuantizedVectorsFormatData | 封装样本通过 | 0ABCDL | L |
| L116 | Lucene104ScalarQuantizedVectorsFormatMeta | 封装样本通过 | L | L |
| L117 | Lucene99ScalarQuantizedVectorsFormatMeta | 封装样本通过 | 0ABCDL | L |
| L118 | Lucene102BinaryQuantizedVectorsFormatData | 封装样本通过 | L | L |
| L119 | Lucene102BinaryQuantizedVectorsFormatMeta | 封装样本通过 | L | L |
| L120 | Lucene90CompoundEntries | 封装样本通过 | 0ABCDL | L |
| L121 | Lucene50CompoundEntries | 封装样本通过 | L | L |
| L122 | Lucene90CompoundData | 封装样本通过 | 0ABCDL | L |
| L123 | Lucene50CompoundData | 封装样本通过 | L | L |
