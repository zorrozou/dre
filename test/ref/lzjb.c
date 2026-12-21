/* Optional reference producer on a little-endian Linux lab with OpenZFS
 * 2.4.1 headers. Never linked into DRE. All buffers are new in-memory data. */
#include <sys/zfs_context.h>
#include <sys/abd.h>
#include <sys/zio_compress.h>
#include <stdint.h>
#include <string.h>
#include <stdio.h>

static uint32_t state = 7919;
static unsigned char next_byte(void) {
    state = state*1664525U+1013904223U;
    return state >> 24;
}

int main(void) {
    static unsigned char data[131072], encoded[131072], restored[131072];
    abd_init();
    for (unsigned k=0; k<1248; k++) {
        const size_t len = 512UL<<(k%9);
        const size_t period = (k*19)%(len<2048?len/4:769)+1;
        for (size_t j=0; j<len; j++)
            data[j] = (j<period || ((j+k)%113==0 && k%3==0)) ? next_byte() : data[j-period];
        abd_t *raw=abd_get_from_buf(data,len);
        abd_t *packed=abd_get_from_buf(encoded,len);
        abd_t *unpacked=abd_get_from_buf(restored,len);
        size_t n=zfs_lzjb_compress(raw,packed,len,len,0);
        if (n>0 && n<len) {
            uint32_t hdr[2]={(uint32_t)n,(uint32_t)len};
            if (zfs_lzjb_decompress(packed,unpacked,n,len,0) || memcmp(data,restored,len))
                return 1;
            if (fwrite(hdr,sizeof(hdr),1,stdout)!=1 || fwrite(encoded,1,n,stdout)!=n ||
                fwrite(data,1,len,stdout)!=len)
                return 2;
        }
        abd_free(raw);
        abd_free(packed);
        abd_free(unpacked);
    }
    abd_fini();
    return fflush(stdout) ? 3 : 0;
}
