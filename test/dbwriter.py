"""Opt-in local socket test writer. Never consume a preexisting datadir or SQL."""
from pathlib import Path
from tempfile import TemporaryDirectory
from subprocess import DEVNULL, PIPE, Popen, TimeoutExpired, run
import os
import time


def originals():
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
        def invoke(cmd,sql=None):
            return run(cmd, input=sql, stdout=PIPE, stderr=PIPE, timeout=90, check=True,**here)
        try:
            invoke(base+["--initialize-insecure"])
            client=[home/"bin/mysql","--no-defaults","--no-login-paths","--protocol=SOCKET","--socket="+socket,"--user=root"]
            for mode in ("CRC32","NONE"):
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
                    # Only statements below, on an empty private instance.
                    invoke(client, b"CREATE DATABASE IF NOT EXISTS sample; USE sample; CREATE TABLE IF NOT EXISTS t (s int, v text); INSERT INTO t VALUES(1,repeat('r',2400)); FLUSH BINARY LOGS;")
                    invoke(client, b"USE sample; START TRANSACTION; INSERT INTO t VALUES(7,repeat('y',9301)); UPDATE t SET s=s+1 WHERE s<10; COMMIT; FLUSH BINARY LOGS;")
                    invoke(client, b"USE sample; DELETE FROM t;")
                    live=sorted(root.glob(mode+".[0-9]*"))[-1]
                    result[mode+"-active"]=live.read_bytes()
                    invoke(client,b"SHUTDOWN;")
                    assert proc.wait(timeout=30)==0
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
