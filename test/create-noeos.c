// Independent test generator only, built outside the recovery binary.
// Generate raw LZMA1 without a payload marker, with known uncompressed size.
#include <lzma.h>
#include <stdio.h>
#include <stdint.h>

static uint8_t plain[1U << 20];
static uint8_t out[2U << 20];

int main(void) {
    size_t n = fread(plain, 1, sizeof(plain), stdin);
    if (n >= sizeof(plain) || !feof(stdin) || ferror(stdin)) return 1;
    lzma_options_lzma opts;
    if (lzma_lzma_preset(&opts, 6)) return 2;
    opts.ext_flags = 0;
    opts.dict_size = 1U << 23;
    lzma_filter filters[] = {
        {LZMA_FILTER_LZMA1EXT, &opts}, {LZMA_VLI_UNKNOWN, NULL}
    };
    if (lzma_properties_encode(filters, out) != LZMA_OK) return 3;
    for (unsigned i = 0; i < 8; i++)
        out[5+i] = (uint8_t)((uint64_t)n >> (8*i));
    size_t at = 13;
    if (lzma_raw_buffer_encode(filters, NULL, plain, n, out, &at, sizeof(out)) != LZMA_OK)
        return 4;
    return fwrite(out, 1, at, stdout) == at ? 0 : 5;
}
