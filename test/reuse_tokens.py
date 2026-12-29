"""Return-text counts are separate from actual model billing."""
import os
from pathlib import Path
import sys

from querytokens import offline
from reuse_drill import matrix


if __name__=="__main__":
    assert __debug__ and os.getuid()!=0 and os.getenv("DRE_REMOTE_LAB")=="1" and os.getenv("TIKTOKEN_CACHE_DIR")
    import tiktoken
    import tiktoken.load
    tiktoken.load.read_file=offline
    assert tiktoken.__version__=="0.12.0"
    enc=tiktoken.get_encoding("o200k_base")
    count=lambda text:len(enc.encode_ordinary(text))
    matrix(Path(sys.argv[1]).resolve(),Path(os.environ["DRE_RESTART_TEST"]).resolve(),count,4)
