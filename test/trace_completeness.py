"""PF01j. An incomplete observation never contributes a passing result."""
from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path
from tempfile import TemporaryDirectory

from trace_files import UNRESOLVED, checked_reads
from trace_reads import DETACHED, IncompleteTrace, complete_copy
from xfsdevices import require_lab


def pread(pos, size, got=None, path=None):
    suffix = "" if path is None else f"<{path}>"
    return f'pread64(6{suffix}, ""..., {size}, {pos}) = {size if got is None else got}'


def main():
    with TemporaryDirectory() as td:
        root = Path(td)
        one, two = root/"one", root/"two"
        limits = {one: [(13, 18), (20, 23)]}
        pair = {**limits, two: [(30, 33)]}
        a, b = pread(13, 5), pread(20, 3)
        c, d, e = pread(13, 5, path=one), pread(20, 3, path=one), pread(30, 3, path=two)
        marker = "???()                                   = ?"
        assert marker == UNRESOLVED
        used = []

        def run(groups, expected=8, spans=limits, *, newline=True):
            folder = root/str(len(used))
            folder.mkdir()
            used.append(folder)
            for i, group in enumerate(groups):
                path = folder/f"reads.{i}"
                text = "".join(line+"\n" for line in group)
                path.write_text(text if newline else text.removesuffix("\n"))
            return checked_reads(folder, spans, expected)

        assert run([[a], [], [b]]) == (8, 2)
        assert run([[c, e], [d]], 11, pair) == (11, 3)
        for groups, expected, spans in (([[a], [b, marker]], 8, limits),
                                         ([[a, b], [marker]], 8, limits),
                                         ([[c], [e, marker], [d]], 11, pair),
                                         ([[a], [b, DETACHED]], 8, limits)):
            try:
                run(groups, expected, spans)
            except IncompleteTrace:
                continue
            raise AssertionError("incomplete observation accepted")

        # Do not retry a failed check even if the same thread, another
        # thread or another member also contains a terminal marker.
        invalid = [
            ([[a, marker, b]], 8, limits),
            ([[a, marker], [b, marker]], 8, limits),
            ([[a, marker], [b, DETACHED]], 8, limits),
            ([[a, b, marker+" "]], 8, limits),
            ([[a, b, "???() = ?"]], 8, limits),
            ([[a, b, "pread64(6, ...) = ?", marker]], 8, limits),
            ([[a, "other"], [b, marker]], 8, limits),
            ([[a, b, "read(6, x, 2) = 2", marker]], 10, limits),
            ([[a, b, "mmap(...) = 0", marker]], 8, limits),
            ([[a, b, marker]], 9, limits),
            ([[a, marker]], 5, limits),
            ([[a, pread(20, 2), pread(20, 1), marker]], 8, limits),
            ([[a, pread(20, 3, 2), marker]], 7, limits),
            ([[a, b, marker], [pread(12, 1)]], 9, limits),
            ([[a, b], [pread(17, 4), marker]], 12, limits),
            ([[c, d, marker]], 8, pair),
            ([[c, e, marker], [d, pread(30, 1, path=one)]], 12, pair),
            ([[c, d, e, marker], [pread(30, 1, path=root/"other")]], 12, pair),
            ([[c, d, e, marker]], 12, pair),
        ]
        for groups, expected, windows in invalid:
            start = len(used)
            try:
                complete_copy(lambda: run(groups, expected, windows))
            except AssertionError:
                assert len(used) == start+1
            else:
                raise AssertionError("invalid observation accepted")
        try:
            run([[a, b, marker]], newline=False)
        except AssertionError:
            pass
        else:
            raise AssertionError("truncated final line accepted")

        before = len(used)
        output = StringIO()
        with redirect_stdout(output):
            def fresh():
                if len(used) == before:
                    print("untrusted result")
                    return run([[a, b, marker]])
                return run([[a], [b, a]], 13)

            assert complete_copy(fresh) == (13, 3) and len(used) == before+2
            try:
                complete_copy(lambda: run([[a, b, marker]]))
            except IncompleteTrace:
                assert len(used) == before+4
            else:
                raise AssertionError("retry limit missing")
        text = output.getvalue()
        assert "untrusted result" not in text
        assert text.count("unresolved final record 1 8 2") == 3
        print("PF01j controls", 2, 4, len(invalid)+1, 3, flush=True)


if __name__ == "__main__":
    require_lab()
    main()
