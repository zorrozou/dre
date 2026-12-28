"""Optional upstream PostgreSQL writer with private Unix socket and no existing data."""
import os
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory


def originals(checks=True,segment=1):
    assert os.getenv("DRE_REMOTE_LAB")=="1" and __debug__ and os.getuid()!=0
    root=Path(os.environ["DRE_PG_BASE"]).resolve()
    with TemporaryDirectory() as d:
        home=Path(d)
        assert home.stat().st_mode&0o077==0 and len(os.fsencode(d))<85
        db=home/"data"
        env={k:v for k,v in os.environ.items() if k in ("PATH","LD_LIBRARY_PATH","LC_ALL")}
        env.update(dict(HOME=d,TMPDIR=d,PGHOST=d,PGUSER="sample",PGDATABASE="postgres"))
        def run(tool,*args,sql=None):
            p=subprocess.run([root/"bin"/tool,*args],input=sql,cwd=d,env=env,timeout=90,capture_output=True,text=True)
            if p.returncode:
                raise RuntimeError(tool,p.returncode,p.stderr[-390:],p.stdout[-200:])
            return p.stdout
        def query(s):
            return run("psql","-X","-qAt","-v","ON_ERROR_STOP=1","-f","-",sql=s).strip()
        run("initdb","-D",db,"--no-locale","--no-sync","--auth-local=trust","--auth-host=reject",
            "--data-checksums" if checks else "--no-data-checksums","-U","sample","--wal-segsize="+str(segment))
        conf=["listen_addresses = ''","unix_socket_directories = '"+d+"'","shared_buffers='16MB'",
              "autovacuum=off","jit=off","logging_collector=off","unix_socket_permissions=0700",
              "min_wal_size='32MB'","max_wal_size='128MB'","wal_keep_size='32MB'"]
        (db/"postgresql.auto.conf").write_text("\n".join(conf)+"\n")
        run("pg_ctl","-D",db,"-l",home/"log","-w","start")
        try:
            assert query("show listen_addresses;")==""
            assert query("show data_checksums;")==("on" if checks else "off")
            query("""CREATE TABLE tiny (n integer, t text);
INSERT INTO tiny VALUES(3,'dre sample'),(11,NULL),(6,'end');
CREATE TABLE many (n integer primary key, x text, y text);
CREATE TABLE loose (n integer, t text) WITH (fillfactor=50);
CREATE TABLE wide (n integer, x text);
ALTER TABLE wide ALTER COLUMN x SET STORAGE EXTERNAL;
CHECKPOINT;""")
            query("select pg_switch_wal();")
            start=query("SELECT pg_current_wal_insert_lsn();")
            query("""INSERT INTO many SELECT i,repeat('z',i%600),case when i%5>0 then 'demo' end FROM generate_series(1,7000) i;
UPDATE many SET y=NULL WHERE n%17=0;
DELETE FROM many WHERE n%7=0;
INSERT INTO loose SELECT i,repeat('a',50) FROM generate_series(1,1053) i;
UPDATE loose SET t='update' WHERE n%3=1;
INSERT INTO wide SELECT i,repeat('xx',10000) FROM generate_series(1,10) i;
VACUUM (ANALYZE) loose;
CHECKPOINT;""")
            paths={}
            for relation in ("tiny","many","loose","wide","many_pkey"):
                path=query(f"SELECT pg_relation_filepath('{relation}');")
                assert re.fullmatch("base/[0-9]+/[0-9]+",path)
                paths[relation]=db/path
            assert query("SELECT count(*) FROM many;")=="6000"
            query("SELECT pg_switch_wal();")
            end=query("SELECT pg_current_wal_insert_lsn();")
        finally:
            run("pg_ctl","-D",db,"-m","fast","-w","stop")
        if checks:
            report=run("pg_checksums","--check","-D",db)
            assert re.search(r"Bad checksums:\s+0\b",report),report
        files={k:p.read_bytes() for k,p in paths.items()}
        def lsn(s):
            a,b=s.split("/")
            return int(a,16)<<32|int(b,16)
        lo,hi=lsn(start),lsn(end)
        size=segment<<20
        assert lo<size<<12 and hi>lo and hi%size in (0,40) and lo%size<=40,(start,end,size)
        hi-=hi%size
        end=f"{hi>>32:X}/{hi&0xffffffff:X}"
        folder=db/"pg_wal"
        wal={i*size:(folder/f"0000000100000000{i:08X}").read_bytes() for i in range(lo//size,hi//size)}
        assert all(len(b)==size for b in wal.values())
        output=run("pg_waldump","-p",folder,"-s",start,"-e",end,"--stats=record")
        assert "Heap" in output and "Btree" in output and "XLOG" in output
        return files,wal
