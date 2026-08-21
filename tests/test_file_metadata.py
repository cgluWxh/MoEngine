from __future__ import annotations

import tempfile
import unittest
from pathlib import Path

from server.file_metadata import inspect_file


class FileMetadataTests(unittest.TestCase):
    def test_notekit_owner_size_and_storage_key_are_populated(self) -> None:
        with tempfile.TemporaryDirectory() as temporary_directory:
            data_root = Path(temporary_directory) / "data"
            path = data_root / "files" / "505322" / "d41d8cd98f00b204e9800998ecf8427e.txt"
            path.parent.mkdir(parents=True)
            path.write_bytes(b"")

            metadata = inspect_file(
                path,
                data_root=data_root,
                owner_user_id=505322,
                legacy_info={"name": "empty.txt", "type": "text/plain"},
            )

        self.assertEqual(metadata.created_by_app_id, "notekit")
        self.assertEqual(metadata.owner_user_id, 505322)
        self.assertEqual(metadata.space_id, "user:505322")
        self.assertEqual(metadata.size_bytes, 0)
        self.assertEqual(metadata.storage_key, "files/505322/d41d8cd98f00b204e9800998ecf8427e.txt")
        self.assertEqual(metadata.content_hash, "d41d8cd98f00b204e9800998ecf8427e")
        self.assertEqual(metadata.original_name, "empty.txt")


if __name__ == "__main__":
    unittest.main()

