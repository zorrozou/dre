/* Test-only reference reader/writer. Input and output are synthetic packets. */
#include <ogg/ogg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static void packet_size(unsigned long n) {
    for (int i = 0; i < 4; ++i)
        if (putchar((int)((n >> (8*i)) & 255)) == EOF) exit(3);
}

static int generate(void) {
    ogg_stream_state os;
    if (ogg_stream_init(&os, 172)) return 1;
    static unsigned char data[136911];
    const long sizes[] = {17, 255, 0, 65025, 136911, 13};
    for (int i = 0; i < 6; ++i) {
        for (int j = 0; j < sizes[i]; ++j)
            data[j] = (unsigned char)(17*j + 31*i);
        ogg_packet p = {data, sizes[i], i == 0, i == 5, i, i};
        if (ogg_stream_packetin(&os, &p)) return 2;
        ogg_page page;
        while (ogg_stream_flush(&os, &page)) {
            if (fwrite(page.header, 1, page.header_len, stdout) != (size_t)page.header_len ||
                fwrite(page.body, 1, page.body_len, stdout) != (size_t)page.body_len) return 3;
        }
    }
    return ogg_stream_clear(&os);
}

static int read_packets(void) {
    ogg_sync_state sync;
    ogg_stream_state streams[16];
    int ids[16], count = 0;
    long bytes = 0, used = 0;
    if (ogg_sync_init(&sync)) return 1;
    for (;;) {
        char *buf = ogg_sync_buffer(&sync, 4096);
        if (!buf) return 2;
        size_t n = fread(buf, 1, 4096, stdin);
        if (!n) break;
        bytes += (long)n;
        if (ogg_sync_wrote(&sync, (long)n)) return 3;
        ogg_page page;
        int ok;
        while ((ok = ogg_sync_pageout(&sync, &page))) {
            if (ok < 0) return 4;
            used += page.header_len + page.body_len;
            int id = ogg_page_serialno(&page);
            int i = 0;
            while (i < count && ids[i] != id) ++i;
            if (i == count) {
                if (count >= 16 || !ogg_page_bos(&page) || ogg_stream_init(&streams[i], id)) return 5;
                ids[count++] = id;
            }
            if (ogg_stream_pagein(&streams[i], &page)) return 6;
            ogg_packet p;
            while ((ok = ogg_stream_packetout(&streams[i], &p))) {
                if (ok < 0 || p.bytes < 0) return 7;
                packet_size((uint32_t)id);
                packet_size((unsigned long)p.bytes);
                if (p.bytes && fwrite(p.packet, 1, p.bytes, stdout) != (size_t)p.bytes) return 8;
            }
        }
    }
    for (int i = 0; i < count; ++i) {
        if (!ogg_stream_eos(&streams[i]) || ogg_stream_clear(&streams[i])) return 9;
    }
    if (!count || bytes != used || ferror(stdin) || ferror(stdout)) return 10;
    return ogg_sync_clear(&sync);
}

int main(int argc, char **argv) {
    if (argc == 1) return read_packets();
    return argc == 2 && !strcmp(argv[1], "generate") ? generate() : 11;
}
