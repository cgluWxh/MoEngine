from __future__ import annotations

import datetime as dt
import hashlib
import json
import logging
import mimetypes
import os
import re
import zipfile
from dataclasses import asdict, dataclass
from pathlib import Path
from typing import Any
from xml.etree import ElementTree


MD5_NAME = re.compile(r"^(?P<hash>[0-9a-fA-F]{32})(?:\.[^.]+)?$")


@dataclass(frozen=True, slots=True)
class FileMetadata:
    created_by_app_id: str
    owner_user_id: int
    space_id: str
    storage_key: str
    legacy_path: str
    original_name: str
    extension: str
    mime_type: str
    size_bytes: int
    hash_algorithm: str
    content_hash: str
    width: int | None
    height: int | None
    modified_at: int
    filesystem_created_at: int | None
    source_created_at: int | None
    source_modified_at: int | None
    metadata: dict[str, Any]

    def to_dict(self) -> dict[str, Any]:
        return asdict(self)


def inspect_file(
    path: Path,
    *,
    data_root: Path,
    owner_user_id: int,
    legacy_info: dict[str, Any] | None = None,
) -> FileMetadata:
    legacy_info = legacy_info or {}
    stat = path.stat()
    extension = path.suffix.lower().removeprefix(".")
    mime_type = (
        legacy_info.get("type")
        if isinstance(legacy_info.get("type"), str)
        else None
    ) or mimetypes.guess_type(path.name)[0] or "application/octet-stream"
    original_name = (
        legacy_info.get("name")
        if isinstance(legacy_info.get("name"), str) and legacy_info["name"]
        else path.name
    )

    warnings: list[str] = []
    embedded: dict[str, Any] = {}
    width: int | None = None
    height: int | None = None

    if mime_type.startswith("image/"):
        image_result = _read_image_metadata(path, warnings)
        width = image_result.get("width")
        height = image_result.get("height")
        embedded.update(image_result)
    elif mime_type == "application/pdf" or extension == "pdf":
        embedded.update(_read_pdf_metadata(path, warnings))
    elif extension in {"docx", "xlsx", "pptx"}:
        embedded.update(_read_ooxml_metadata(path, warnings))

    match = MD5_NAME.match(path.name)
    if match:
        hash_algorithm = "md5"
        content_hash = match.group("hash").lower()
        hash_source = "filename"
    else:
        hash_algorithm = "sha256"
        content_hash = _hash_file(path, "sha256")
        hash_source = "content"

    filesystem_created_at = _filesystem_birth_time(stat)
    source_created_at = _parse_timestamp(embedded.get("source_created_at"))
    source_modified_at = _parse_timestamp(embedded.get("source_modified_at"))

    try:
        storage_key = path.relative_to(data_root).as_posix()
    except ValueError as exc:
        raise ValueError(f"File is outside the configured data root: {path}") from exc

    metadata = {
        "hash_source": hash_source,
        "time_source": embedded.get("time_source"),
        "filesystem_created_at": filesystem_created_at,
        "embedded": {
            key: value
            for key, value in embedded.items()
            if key not in {"width", "height"}
        },
        "warnings": warnings,
    }

    return FileMetadata(
        created_by_app_id="notekit",
        owner_user_id=owner_user_id,
        space_id=f"user:{owner_user_id}",
        storage_key=storage_key,
        legacy_path=f"data/{storage_key}",
        original_name=original_name,
        extension=extension,
        mime_type=mime_type,
        size_bytes=stat.st_size,
        hash_algorithm=hash_algorithm,
        content_hash=content_hash,
        width=width,
        height=height,
        modified_at=int(stat.st_mtime),
        filesystem_created_at=filesystem_created_at,
        source_created_at=source_created_at,
        source_modified_at=source_modified_at,
        metadata=metadata,
    )


def _hash_file(path: Path, algorithm: str) -> str:
    digest = hashlib.new(algorithm)
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _filesystem_birth_time(stat: os.stat_result) -> int | None:
    birth_time = getattr(stat, "st_birthtime", None)
    return int(birth_time) if birth_time is not None else None


def _read_image_metadata(path: Path, warnings: list[str]) -> dict[str, Any]:
    try:
        from PIL import ExifTags, Image
    except ImportError:
        warnings.append("Pillow is not installed; image metadata was not inspected")
        return {}

    try:
        with Image.open(path) as image:
            result: dict[str, Any] = {"width": image.width, "height": image.height}
            exif = image.getexif()
            named = {ExifTags.TAGS.get(key, str(key)): value for key, value in exif.items()}
            created = named.get("DateTimeOriginal") or named.get("DateTimeDigitized")
            modified = named.get("DateTime")
            if created:
                result["source_created_at"] = created
                result["time_source"] = "exif"
            if modified:
                result["source_modified_at"] = modified
            return result
    except Exception as exc:
        warnings.append(f"Image metadata error: {exc}")
        return {}


def _read_pdf_metadata(path: Path, warnings: list[str]) -> dict[str, Any]:
    try:
        from pypdf import PdfReader
    except ImportError:
        warnings.append("pypdf is not installed; PDF metadata was not inspected")
        return {}

    try:
        logging.getLogger("pypdf").setLevel(logging.ERROR)
        metadata = PdfReader(path).metadata
        if not metadata:
            return {}
        result: dict[str, Any] = {"time_source": "pdf_metadata"}
        if metadata.creation_date:
            result["source_created_at"] = metadata.creation_date
        if metadata.modification_date:
            result["source_modified_at"] = metadata.modification_date
        return result
    except Exception as exc:
        warnings.append(f"PDF metadata error: {exc}")
        return {}


def _read_ooxml_metadata(path: Path, warnings: list[str]) -> dict[str, Any]:
    try:
        with zipfile.ZipFile(path) as archive:
            raw = archive.read("docProps/core.xml")
        root = ElementTree.fromstring(raw)
        created = root.find("{http://purl.org/dc/terms/}created")
        modified = root.find("{http://purl.org/dc/terms/}modified")
        result: dict[str, Any] = {"time_source": "ooxml_core_properties"}
        if created is not None and created.text:
            result["source_created_at"] = created.text
        if modified is not None and modified.text:
            result["source_modified_at"] = modified.text
        return result
    except Exception as exc:
        warnings.append(f"Office metadata error: {exc}")
        return {}


def _parse_timestamp(value: Any) -> int | None:
    if value is None:
        return None
    if isinstance(value, (int, float)):
        return int(value)
    if isinstance(value, dt.datetime):
        parsed = value
    elif isinstance(value, str):
        normalized = value.strip()
        if normalized.startswith("D:"):
            normalized = normalized[2:].strip("'")
            match = re.match(r"^(\d{4})(\d{2})(\d{2})(\d{2})(\d{2})(\d{2})", normalized)
            if not match:
                return None
            parsed = dt.datetime(*map(int, match.groups()), tzinfo=dt.timezone.utc)
        else:
            normalized = normalized.replace("Z", "+00:00")
            try:
                parsed = dt.datetime.fromisoformat(normalized)
            except ValueError:
                try:
                    parsed = dt.datetime.strptime(normalized, "%Y:%m:%d %H:%M:%S")
                except ValueError:
                    return None
    else:
        return None
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=dt.timezone.utc)
    return int(parsed.timestamp())
