"""BM03. Count UTF-8 CLI replies for a fixed, verifiable answer. No model calls."""
import os
from pathlib import Path
import sys

from querytokens import offline
from selected_page import scenario
from xfsdevices import require_lab


if __name__ == "__main__":
    require_lab()
    assert os.getenv("TIKTOKEN_CACHE_DIR")
    import tiktoken
    import tiktoken.load
    tiktoken.load.read_file = offline
    assert tiktoken.__version__ == "0.12.0"
    enc = tiktoken.get_encoding("o200k_base")

    def cost(data):
        return len(enc.encode_ordinary(data.decode()))

    exe = Path(sys.argv[1]).resolve(strict=True)
    for trial in range(1, 4):
        for n, wanted in ((1, 1), (16, 3), (96, 3), (512, 3), (130, 65)):
            scenario(exe, n, wanted, cost, trial)
