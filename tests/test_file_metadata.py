from __future__ import annotations

import tempfile
import unittest
from pathlib import Path

from server.file_metadata import inspect_file


class FileMetadataTests(unittest.TestCase):
    def test_content_metadata_uses_sha256(self) -> None:
        with tempfile.TemporaryDirectory() as temporary_directory:
            data_root = Path(temporary_directory) / "data"
            path = data_root / "files" / "505322" / "d41d8cd98f00b204e9800998ecf8427e.txt"
            path.parent.mkdir(parents=True)
            path.write_bytes(b"")

            metadata = inspect_file(
                path,
                original_name="empty.txt",
                mime_type="text/plain",
            )

        self.assertEqual(metadata.size_bytes, 0)
        self.assertEqual(metadata.hash_algorithm, "sha256")
        self.assertEqual(
            metadata.content_hash,
            "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
        )
        self.assertEqual(metadata.original_name, "empty.txt")


if __name__ == "__main__":
    unittest.main()
