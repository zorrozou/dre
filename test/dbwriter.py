"""Opt-in local socket test writer. Never consume a preexisting datadir or SQL."""
from pathlib import Path
from tempfile import TemporaryDirectory
from subprocess import DEVNULL, PIPE, Popen, TimeoutExpired, run
import os
import time


def originals(*,pagesize=None):
    home=Path(os.environ["DRE_MYSQL_BASE"]).resolve()
    assert os.getuid()!=0 and os.environ.get("DRE_REMOTE_LAB")=="1" and __debug__
    result={}
    with TemporaryDirectory() as d:
        root=Path(d)
        assert root.stat().st_mode & 0o077 == 0
        here=dict(cwd=d,env={k:v for k,v in os.environ.items() if k in ("PATH","LC_ALL","LD_LIBRARY_PATH")})
        here["env"].update({"HOME":d,"TMPDIR":d,"MYSQL_HOME":d})
        socket=str(root/"u.sock")
        base=[home/"sbin/mysqld","--no-defaults","--basedir="+str(home),"--datadir="+str(root/"data"),
              "--pid-file="+str(root/"d.pid"),"--tmpdir="+d,"--socket="+socket,
              "--skip-networking","--mysqlx=OFF","--skip-name-resolve","--server-id=271",
              "--secure-file-priv=NULL","--innodb-buffer-pool-size=32M","--innodb-redo-log-capacity=16M",
              "--auto-generate-certs=OFF","--log-error="+str(root/"db.log")]
        if pagesize is not None:
            assert pagesize in (4096,8192,16384,32768,65536)
            base+=["--innodb-page-size="+str(pagesize),"--innodb-file-per-table=ON",
                   "--innodb-checksum-algorithm=crc32","--innodb-fast-shutdown=0"]
        def invoke(cmd,sql=None):
            return run(cmd, input=sql, stdout=PIPE, stderr=PIPE, timeout=90, check=True,**here)
        try:
            invoke(base+["--initialize-insecure"])
            client=[home/"bin/mysql","--no-defaults","--no-login-paths","--protocol=SOCKET","--socket="+socket,"--user=root"]
            for mode in (("CRC32",) if pagesize else ("CRC32","NONE")):
                proc=Popen(base+["--log-bin="+str(root/mode),"--binlog-checksum="+mode],
                           stdout=DEVNULL,stdin=DEVNULL,stderr=PIPE,**here)
                try:
                    for _ in range(200):
                        if proc.poll() is not None:
                            raise RuntimeError(proc.stderr.read()[:190])
                        if Path(socket).exists() and run(client+["-e","SELECT 1"],timeout=8,stdout=DEVNULL,stderr=DEVNULL,**here).returncode==0:
                            break
                        time.sleep(.05)
                    else: raise RuntimeError("local writer did not start")
                    if pagesize:
                        write_tables(invoke,client)
                    else:
                        # Only statements below, on an empty private instance.
                        invoke(client, b"CREATE DATABASE IF NOT EXISTS sample; USE sample; CREATE TABLE IF NOT EXISTS t (s int, v text); INSERT INTO t VALUES(1,repeat('r',2400)); FLUSH BINARY LOGS;")
                        invoke(client, b"USE sample; START TRANSACTION; INSERT INTO t VALUES(7,repeat('y',9301)); UPDATE t SET s=s+1 WHERE s<10; COMMIT; FLUSH BINARY LOGS;")
                        invoke(client, b"USE sample; DELETE FROM t;")
                        live=sorted(root.glob(mode+".[0-9]*"))[-1]
                        result[mode+"-active"]=live.read_bytes()
                    invoke(client,b"SHUTDOWN;")
                    assert proc.wait(timeout=30)==0
                    if pagesize:
                        for name in ("empty1","tiny","many","lob"):
                            path=root/"data"/"sample"/(name+".ibd")
                            invoke([home/"bin/innochecksum","--strict-check=crc32",path])
                            assert b"Table" in invoke([home/"bin/ibd2sdi",path]).stdout
                            result[name]=path.read_bytes()
                    else:
                        for f in sorted(root.glob(mode+".[0-9]*")):
                            invoke([home/"bin/mysqlbinlog","--no-defaults","--verify-binlog-checksum",f])
                            result[f.name]=f.read_bytes()
                finally:
                    if proc.poll() is None:
                        proc.terminate()
                        try: proc.wait(timeout=15)
                        except TimeoutExpired:
                            proc.kill()
                            proc.wait()
                    proc.stderr.close()
        except Exception:
            logfile=root/"db.log"
            if logfile.is_file():
                for row in logfile.read_text().splitlines()[-10:]:
                    if "[ERROR]" in row: print(row[:225])
            raise
    return result


def write_tables(invoke,client):
    invoke(client,b"""CREATE DATABASE sample;
USE sample;
CREATE TABLE empty1 (n INT PRIMARY KEY) ENGINE=InnoDB;
CREATE TABLE tiny (n INT PRIMARY KEY, t TEXT) ENGINE=InnoDB;
INSERT INTO tiny VALUES(1,'demo'),(3,NULL),(5,'end');
CREATE TABLE many (n INT PRIMARY KEY, label VARCHAR(20), t TEXT, INDEX(label)) ENGINE=InnoDB;
INSERT INTO many WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<839)
 SELECT n,CONCAT('group-',n%8),REPEAT('z',500+n%33) FROM seq;
UPDATE many SET t='new' WHERE n%5=0;
DELETE FROM many WHERE n%17=0;
CREATE TABLE lob (n INT PRIMARY KEY, v LONGBLOB) ENGINE=InnoDB ROW_FORMAT=DYNAMIC;
INSERT INTO lob VALUES(11,REPEAT('abc',43000)),(19,REPEAT('y',203221));
""")
    counts=invoke(client+["-BN"],b"USE sample; SELECT COUNT(*) FROM many; SELECT SUM(LENGTH(v)) FROM lob;")
    assert counts.stdout.split()==[b"790",b"332221"]
