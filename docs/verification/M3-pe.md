# FC03c.4 · PE32 和 PE32+ 的文件尾部

2026-12-21，指定远端 Linux amd64，F014。显式选择 `--driver pe`。根据 [Microsoft PE 格式说明](https://learn.microsoft.com/en-us/windows/win32/debug/pe-format)区分文件偏移、加载后的相对地址和虚拟大小。整个测试只生成与读取原件，未运行恢复的程序。

[校验器](../../internal/validate/binary/pe.go)要求 DOS 头指向 PE 签名，核对机器类型与常见字长、可选头、目录空间、节对齐和实际文件范围。查找最后一个被引用的字节时还处理以下附属结构。

- COFF 符号和紧随其后的字符串表。Go 产生的样本即使条目为零仍保留表地址。
- 根据相对虚拟地址确定调试目录的文件位置，检查调试记录的原始数据指针。含有两个地址时，要求二者映射一致。
- 属性证书表的地址按文件偏移处理，逐条按 8 字节对齐检查记录长度。只看范围和封装，载荷作为不透明数据。

## 原件和计分

[独立测试](../../test/peobjects.py)使用 10 件受控输入覆盖两种字长和五种布局，另用 Go 1.26.8 为 Windows 386、amd64、arm64 生成三件。用 GCC 15.2 和 GNU binutils 2.46 的两种目标模式生成四件 EXE 与 DLL。分别用 objdump 和 file 识别，Go 单元样本另用 [debug/pe](../../internal/validate/binary/pe_test.go)对照。

| 布局 | 旧工具六种配置的正确并集 | DRE 逐字节相同 |
| --- | ---: | ---: |
| 4096 字节对齐 | 6/17 | 17/17 |
| 第一件偏移 79，文件间隔一字节 | 0/17 | 17/17 |

原件共 3468908 字节。按[原工具对照规则](M3-lengths.md)记录每件结果。对齐的旧版默认输出中 10 件只留下前缀，合计少 7788 字节。四个 GNU 生成的文件在最后一节之后还有符号及字符串。另六个是合成的附表。Windows arm64 样本未命中。DRE 同时核对相邻、4 MiB 交界、6 种窗口、末字节截断、21 处变异、授权边界和丢失 17 字节。50 万次随机输入和 32 轮竞态通过。

## 仍有限制

每个 DOS 头后至 PE 头的距离上限 16 MiB，最多 96 个节，调试和属性记录分别上限 4096 项。附表只覆盖本组可明确定位的布局。无引用的安装包尾部、其他封装、非标准节表和离散碎片仍需另外处理。结果为 `structured`，未验证签名有效性、正文原样或程序可运行性。没有 Windows 实机测试。

```sh
export DRE_REMOTE_LAB=1
scripts/verify.sh
DRE_EXE=1 python3 test/peobjects.py "$DRE" "$LEGACY_FILE_CARVER" "$NEW_PRIVATE_EVIDENCE"
go test ./internal/validate/binary -run '^$' -fuzz '^FuzzPE$' -parallel=8 -fuzztime=500000x
go test -race -count=32 ./internal/validate/binary ./internal/carve
```

默认只运行合成测试。扩展测试需 gcc、ld 的 i386pe 和 i386pep 模式、objcopy、objdump、file 和 Go 工具链。
