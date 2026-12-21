# FC03c.3 · ELF 文件长度和内存长度

2026-12-21，指定远端 Linux amd64。F013 对应 `--driver elf`。按 [ELF 头](https://gabi.xinuos.com/elf/02-eheader.html)、[节表](https://gabi.xinuos.com/elf/03-sheader.html)和[程序头](https://gabi.xinuos.com/elf/07-pheader.html)的实际文件范围判断。仅作数据恢复和结构核对，不运行恢复结果。

## 实测

[独立程序](../../test/elfobjects.py)构造四种 32、64 位大小端数据，使用 GCC 15.2 和 GNU binutils 2.46 产生两个可重定位文件、两个共享库、两个程序、一个移除节表的程序。用 Go 1.26.8 为 386、amd64、MIPS、PPC64 交叉编译四份。15 件共 5020627 字节，均用 `readelf -hW -lW -SW` 核对。用[旧工具六种配置](M3-lengths.md)和 DRE 在同一镜像上逐件与原件比对。

| 摆放 | 旧版命中并集 | DRE 命中 |
| --- | ---: | ---: |
| 4096 字节对齐 | 8/15 | 15/15 |
| 第一份偏移 79，间隔一字节 | 1/15 | 15/15 |

旧版默认对齐时，Go 386 原长 1118334 字节，仅生成 772 字节相同前缀。Go amd64 原长 1200254 字节，仅生成 1240 字节前缀。这两个文件的节表排在正文之前。删除节表的程序在本组仍能通过段范围确定 12304 字节。旧版在错位组的 32 位共享库恰好命中，统计时保留了这件。

另测一个 65284 节、4179208 字节的扩展编号目标文件，节数和字符串节位置都从第 0 节取得。独立核对 1 GiB 纯内存区、19 处头部或节表变异、截短、错位、相邻、4 MiB 交界、指定缺口、分片交付及范围限制。用 [Go 标准库读取段](../../internal/validate/binary/elf_test.go)对照，50 万次随机输入和 32 轮竞态检查通过。

## 判定范围

[校验器](../../internal/validate/binary/elf.go)先检验字长、顺序、类型、主表和扩展编号，读取程序头的文件范围和实际有内容的节。检查表格边界、对齐、互斥的节、名字表首尾、条目长度等约束。程序段可以覆盖主头和节。`p_memsz` 和 `SHT_NOBITS` 的内存需求不计入文件长度。程序头和节表各限 131072 项。

结构通过只给 `structured`。无法仅凭这些字段推定未引用的尾随数据、来源文件名、内容完整性或运行行为。尚未系统验证真实 core 文件、非标准或重叠节、截断表修复、平台特有的装载约定或碎片重组。

```sh
export DRE_REMOTE_LAB=1
scripts/verify.sh
DRE_EXE=1 python3 test/elfobjects.py "$DRE" "$LEGACY_FILE_CARVER" "$NEW_PRIVATE_EVIDENCE"
go test ./internal/validate/binary -run '^$' -fuzz '^FuzzELF$' -parallel=8 -fuzztime=500000x
go test -race -count=32 ./internal/validate/binary ./internal/carve
```

普通测试只用 Python 构造四件。扩展测试需要 gcc、ld、strip、readelf 和 Go 跨目标构建，可另设 `DRE_FORMAT_CACHE` 指定测试编译缓存。GCC 的调试区长度等会随工具和临时路径变化，每次重新保留独立原件。
