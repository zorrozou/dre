# CP03b　功能与规则逐项记录

[判定方法与限制](CP03-matrix.md) · [首版验收条件](../ACCEPTANCE.md)

## 功能组

链接仅代表相关样本。各组尚需完成最后一列的对照。

| 组 | 目标 | 已有记录 | 待完成的对照 |
| --- | --- | --- | --- |
| E01 | 四种恢复模式 | [部分样本](ET03-open-fragments.md) | 核对间接页及删除名字后的内联、单段、多段和稀疏写入。ET03l、ET03m 各 72 件，ET03n 与 [ET03o](ET03-filled-reservations.md) 各 48 件，[ET03p](ET03-partial-reservation.md) 与 [ET03q](ET03-staged-reservation.md) 各 72 件，均按各自样本交付。[ET03r](ET03-open-leaf.md)和[ET03s](ET03-open-leaves.md)分别增加 15 组单页与多页索引的同卷比较。ET03k 中旧工具命中的一件带撤销记录的原件仍需外部摘要 |
| E02 | 日志历史 | [部分样本](M3-usage.md) | 对照覆盖、撤销、空提交和保留策略下的同一版本 |
| E03 | 日志变体 | [部分样本](M3-fast-commit.md) | 外部日志和不同格式的只读回放仍需逐路径比较 |
| E04 | 损坏与重建 | [部分样本](M3-prior-orphan.md) | 补齐新旧布局组合、不同占用状态与错误几何 |
| E05 | Lucene 与原始树 | [部分样本](M3-lucene.md) | 编码名实验未覆盖所有树形分片与块长多解 |
| E06 | 导出与续跑 | [部分样本](OS02-names.md) | 可选可读名、并发和中断后交付已对照，继续核对旧命名与扫描断点 |
| E07 | 诊断工具 | [部分样本](ET08-raw-linux.md) | 已核对整卷记录、独立记录与手工偏移、按表定位。无卷头时只解释字段。其他创建系统及受损布局仍需逐项对照 |
| X01 | 结构化证据 | [部分样本](XF03-attrleaf.md) | 内置日志、反向映射、扩展属性和符号链接已有分项对照，[多叶属性索引](XF03-attrtree.md)已验证到两层，[属性映射树](XF03-attrbmap.md)已核实交错分配，继续核对外置日志及更多映射层级 |
| X02 | 物理扫描 | [部分样本](XF04-search.md) | 已核空闲区、EOF、共享与反向映射、物理槽及无日志搜索，继续对照多段重叠与复用 |
| X03 | 历史内容 | [部分样本](XF05-truncate.md) | 普通区、实时区、分次预留和截短后的旧区间已有对照，仍需循环日志与更复杂的分配结构 |
| X04 | 损坏卷与设备 | [部分样本](M3-xfs-truncated.md) | 核对错位、旧卷、实时区与继续读取的退出语义 |
| X05 | 现代 XFS | [部分样本](XF07-final-names.md) | 短目录和单块目录已核对硬链接、同名替换与清空，另核对[两页目录的旧名和解绑](XF07-leaf-history.md)。已核对单层节点下多张叶页的初始历史名称。核实稳定布局内三次后续名称变化，旧名不作授权。另核对[父指针](XF07-parent.md)、[属性树](XF07-parent-trees.md)、[用户值与链接目标](XF07-parent-streams.md)和[区间交换](XF07-exchange.md)的现存对象。更深索引、历史父指针及未完成交换仍需逐项验证 |
| X06 | 操作模式 | [部分样本](CP02-sparse.md) | 稀疏文件、复制上限和物理槽搜索已有独立对照，继续核实组合选项、并发性能及两套旧入口的差异 |
| F01 | 二进制规则表 | [下表](#规则) | 逐个补正例并验证冲突、伪头、分值和终止条件 |
| F02 | 定界和误报 | [部分样本](M3-boundaries.md) | [多图索引](FC03-multi-picture.md)已核相邻成员和冲突，[ZIP 本地记录](FC03-zip-entry.md)已核缺目录和成员损坏，[XML 和 JAR](FC03-zip-documents.md)已核内容，继续补其他容器与弱签名的内嵌、损坏和预算样本 |
| F03 | 文本与业务线索 | [部分样本](FC06-blocks.md) | 33 类文本、日志与旧分块线索已核样本，继续混合语料、阈值和版本测试 |
| F04 | 原始分片 | [部分样本](FC08-raw.md) | 五档块长和末尾差异有记录，仍需叠加扫描选项 |
| F05 | 扫描控制 | [部分样本](FC09-window.md) | 已核块选择、大小、预估、统计、分页、限时、并发、参考分、输出前缀及两类窗口，继续核对叠加参数和格式变体 |
| F06 | 目录重建 | [部分样本](ET08-intervals.md) | 连续改名、复用及中间最多 16 笔其他提交已按样本核对。[索引根](ET08-index-root.md)及直接连接多张叶页时的相邻删除已有样本，另核实[空提交及回绕](ET08-index-empty.md)。已补[一级中间页](ET08-index-branches.md)及[读量对照](ET08-index-reads.md)，仍需补更深历史索引及断链 |
| F07 | 另外两仓 | [部分样本](FC07-xfs.md) | XFS 21 项各有一组对照。仍需多版本、合并冲突及 ext4 逻辑流专用边界 |
| N01 | 普通文件与目录 | [部分样本](NT03-history.md) | 硬链接、空文件与非驻留前段被占用已共存。[小目录](NT03-resident-index.md)和[大目录](NT03-directory-pages.md)分别补充 16 和 20 条未确认名称。仍需原生 Windows 混合样本 |
| N02 | 版本与复用 | [部分样本](NT03-overlap.md) | 同名重建和再次释放后，[初次筛选](NT03-filtered-overlap.md)仍保留已观察到的重叠。继续核对原生 Windows 和不完整记录 |
| N03 | 复杂流 | [部分样本](NT04-deleted-mixed.md) | 四种簇大小已核对混合流删除前后、名称失效与属性列表联合缺口。继续补原生 Windows 和其他生成器 |
| N04 | 损坏与降级 | [部分样本](NT05-array.md) | 补充[两份精简快照与轮转阵列](IT03-ntfs-thin.md)、[记录位图分段](NT05-record-bitmap.md)、[共享扩展记录](NT05-packed-records.md)和[卷位图分段](NT05-volume-bitmap.md)。仍需原生 Windows 对照及自然分段现场卷 |
| B01 | 日常删除与损坏卷 | 未单独核对 | 两款商业工具均待独立盲评 |
| B02 | 分区丢失与重格式化 | 未单独核对 | 两款商业工具均待独立盲评 |
| B03 | 文件雕刻与自定义规则 | [部分样本](FC05-rules.md) | 已验证模板和逻辑流，仍需两款商业工具独立盲评 |
| B04 | 结果筛选与复核 | 未单独核对 | 两款商业工具均待独立盲评 |
| B05 | LVM2 与 Linux MD 重组 | 未单独核对 | 两款商业工具均待独立盲评 |

## 规则

两列旧结果按原件长度和摘要判断。0 是默认配置，A 到 E 是 512、1024、2048、4096、65536 字节档，L 是原有 Lucene 专用程序。X 编号单独用 X、G 表示旧 XFS C 版和 Go 版。短横线表示运行后没有同长同摘要的产物，空白表示未比较。

T 编号只判文本片段。两列分别是密集组及首段前放 73 个空格的错位组。旧工具另开文本开关，任一例原样交付即记录该模式，标签和短例见[文本对照](FC06-text.md)。DRE 需两例及短例均通过。

F063 的 [分块线索](FC06-hint.md)仅按片段计，签名无法证明日志有效。[官方日志核对](FC06-translog.md)另验，不能重复计数。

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
| F029 | gzip-any | 已核 256 种方法值，仅与 F028 重合 |  |  |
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
| F050 | Lucene-fdt | 正例通过 | - | - |
| F051 | Lucene-fdt-high | 正例通过 | - | - |
| F052 | Lucene-fdt-zstd | 正例通过 | - | - |
| F053 | Lucene-fdx | 正例通过 | - | - |
| F054 | Lucene-fnm | 正例通过 | - | - |
| F055 | Lucene-si | 正例通过 | - | - |
| F056 | Lucene-cfs | 正例通过 | - | - |
| F057 | Lucene-cfe | 正例通过 | - | - |
| F058 | Lucene-dvm | 正例通过 | - | - |
| F059 | Lucene-tim | 正例通过 | - | - |
| F060 | Lucene-tip | 正例通过 | - | - |
| F061 | Lucene-dvd | 正例通过 | - | - |
| F062 | Lucene-kdd | 正例通过 | - | - |
| F063 | ES-translog | 线索片段通过 | 0ABCDE | - |
| F064 | MySQL-binlog | 正例通过 | - | - |
| F065 | Lucene | 正例通过 | 0ABCD | - |
| F066 | SSHKey | 未运行 |  |  |
| F067 | PGPKey | 未运行 |  |  |
| F068 | PEM | 未运行 |  |  |
| F069 | DER | 未运行 |  |  |
| T001 | C/C++ | 片段样本通过 | 0ABCDE | 0ABCDE |
| T002 | Python | 片段样本通过 | 0ABCDE | 0ABCDE |
| T003 | Java | 片段样本通过 | 0ABCDE | 0ABCDE |
| T004 | Go | 片段样本通过 | 0ABCDE | 0ABCDE |
| T005 | Rust | 片段样本通过 | 0ABCDE | 0ABCDE |
| T006 | JavaScript | 片段样本通过 | 0ABCDE | 0ABCDE |
| T007 | TypeScript | 片段样本通过 | 0ABCDE | 0ABCDE |
| T008 | Shell | 片段样本通过 | 0ABCDE | 0ABCDE |
| T009 | Ruby | 片段样本通过 | 0ABCDE | 0ABCDE |
| T010 | PHP | 片段样本通过 | 0ABCDE | 0ABCDE |
| T011 | Perl | 片段样本通过 | 0ABCDE | 0ABCDE |
| T012 | Makefile | 片段样本通过 | - | - |
| T013 | CMake | 片段样本通过 | 0ABCDE | 0ABCDE |
| T014 | Dockerfile | 片段样本通过 | 0ABCDE | 0ABCDE |
| T015 | SQL | 片段样本通过 | - | - |
| T016 | HTML | 片段样本通过 | 0ABCDE | 0ABCDE |
| T017 | CSS | 片段样本通过 | 0ABCDE | 0ABCDE |
| T018 | Markdown | 片段样本通过 | 0ABCDE | 0ABCDE |
| T019 | JSON | 片段样本通过 | 0ABCDE | 0ABCDE |
| T020 | YAML | 片段样本通过 | 0ABCDE | 0ABCDE |
| T021 | XML | 片段样本通过 | 0ABCDE | 0ABCDE |
| T022 | TOML | 片段样本通过 | 0ABCDE | 0ABCDE |
| T023 | INI | 片段样本通过 | 0ABCDE | 0ABCDE |
| T024 | dotenv | 片段样本通过 | - | - |
| T025 | CSV | 片段样本通过 | 0ABCDE | 0ABCDE |
| T026 | Lua | 片段样本通过 | 0ABCDE | 0ABCDE |
| T027 | Kotlin | 片段样本通过 | 0ABCDE | 0ABCDE |
| T028 | Swift | 片段样本通过 | 0ABCDE | 0ABCDE |
| T029 | Scala | 片段样本通过 | 0ABCDE | 0ABCDE |
| T030 | Haskell | 片段样本通过 | 0ABCDE | 0ABCDE |
| T031 | R | 片段样本通过 | 0ABCDE | 0ABCDE |
| T032 | TeX/LaTeX | 片段样本通过 | 0ABCDE | 0ABCDE |
| T033 | GraphQL | 片段样本通过 | 0ABCDE | 0ABCDE |
| X001 | elf | 正例通过 | - | - |
| X002 | png | 正例通过 | X | - |
| X003 | jpg | 正例通过 | X | - |
| X004 | gif | 正例通过 | X | - |
| X005 | bmp | 正例通过 | X | - |
| X006 | pdf | 正例通过 | - | - |
| X007 | zip | 正例通过 | X | - |
| X008 | gz | 正例通过 | - | - |
| X009 | bz2 | 正例通过 | - | - |
| X010 | sqlite | 正例通过 | X | - |
| X011 | tiff | 正例通过 | - | - |
| X012 | tiff | 正例通过 | - | - |
| X013 | riff | 正例通过 | X | - |
| X014 | 7z | 正例通过 | - | - |
| X015 | mp4 | 正例通过 | X | - |
| X016 | mkv | 正例通过 | - | - |
| X017 | rpm | 正例通过 | - | - |
| X018 | lucene | 正例通过 | - | - |
| X019 | innodb | 正例通过 | X | - |
| X020 | pgwal | 正例通过 | - | - |
| X021 | pgheap | 正例通过 | - | - |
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
