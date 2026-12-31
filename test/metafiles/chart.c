#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <uemf.h>

static EMFTRACK *et;
static EMFHANDLES *ht;
static void emit(char *rec) {
    if (!rec) exit(8);
    emf_append((U_ENHMETARECORD*)rec,et,U_REC_FREE);
}

int main(int argc,char **argv) {
    if (argc!=3) return 2;
    int n=atoi(argv[2]);
    if (n<1 || n>20000) return 3;
    emf_start(argv[1],4096,4096,&et);
    emf_htable_create(32,32,&ht);
    if (!et || !ht) return 4;
    U_RECTL frame=rectl_set(point32_set(0,0),point32_set(16000,12000));
    U_RECTL bounds=rectl_set(point32_set(0,0),point32_set(640,480));
    uint16_t text[]={'D','R','E',0,'L','a','b',0,0};
    emit(U_EMRHEADER_set(bounds,frame,NULL,n==1?0:9,n==1?NULL:text,sizel_set(1280,960),sizel_set(320,240),0));
    U_POINTL pts[4]={point32_set(10,40),point32_set(35,8),point32_set(95,75),point32_set(515,300)};
    for(int i=0;i<n;i++){
        U_RECTL rect=rectl_set(point32_set(16+i%150,20),point32_set(216+i%150,240));
        emit(U_EMRRECTANGLE_set(rect));
        emit(U_EMRELLIPSE_set(rect));
        emit(U_EMRMOVETOEX_set(point32_set(20,20)));
        emit(U_EMRLINETO_set(point32_set(400,300)));
        emit(U_EMRPOLYLINE_set(bounds,4,pts));
    }
    emit(U_EMREOF_set(0,NULL,et));
    emf_finish(et,ht);
    emf_htable_free(&ht);
    emf_free(&et);
    return 0;
}
