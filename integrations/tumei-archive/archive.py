"""Archive authenticated Tumei results before the API publishes task completion."""
import base64
import hashlib
import hmac
import json
import os
import tempfile
import time

import boto3
import psycopg
import requests
from botocore.config import Config

env = os.environ
bucket = env["MEDIA_S3_BUCKET"]
store = boto3.client("s3", endpoint_url=env["MEDIA_S3_ENDPOINT"], region_name="us-east-1",
                     aws_access_key_id=env["MEDIA_S3_ACCESS_KEY"],
                     aws_secret_access_key=env["MEDIA_S3_SECRET_KEY"],
                     config=Config(signature_version="s3v4", s3={"addressing_style": "path"}))
secret = hmac.digest(env["TOONFLOW_HANDOFF_SECRET"].encode(), b"unified-media-v1", "sha256").hex().encode()


def encode(data):
    return base64.urlsafe_b64encode(data).rstrip(b"=")


def playback_url(key):
    payload = encode(json.dumps({"key": key}, separators=(",", ":")).encode())
    token = payload + b"." + encode(hmac.digest(secret, payload, "sha256"))
    return env["MIDCODE_PUBLIC_ORIGIN"].rstrip("/") + "/studio-preview/media/" + token.decode()


def archive(uid, owner, credential):
    digest = hashlib.sha256()
    size = 0
    with tempfile.TemporaryFile() as output:
        with requests.get("https://tumeiapi.com/v1/videos/" + uid + "/content",
                          headers={"Authorization": "Bearer " + credential},
                          timeout=(10, 60), stream=True) as response:
            response.raise_for_status()
            for chunk in response.iter_content(128 * 1024):
                size += len(chunk)
                if size > 512 * 1024 * 1024:
                    raise ValueError("video exceeds archive limit")
                digest.update(chunk)
                output.write(chunk)
        output.seek(0)
        if output.read(8)[4:] != b"ftyp":
            raise ValueError("invalid MP4")
        key = f"video/unified/{owner}/{digest.hexdigest()}"
        output.seek(0)
        store.upload_fileobj(output, bucket, key, ExtraArgs={"ContentType": "video/mp4"})
    link = playback_url(key)
    with requests.get(link, headers={"Range": "bytes=0-7"}, timeout=30, stream=True) as probe:
        if probe.status_code != 206 or probe.raw.read(8)[4:] != b"ftyp":
            raise ValueError("playback verification failed")
    return link


def run_one(db):
    row = db.execute("""
        SELECT a.task_id,a.upstream_id,t.user_id,k.value
        FROM tumei_video_archives a JOIN tasks t ON t.id=a.task_id
        JOIN billing_transactions b ON b.corr_id=t.corr_id AND b.type='charge'
        JOIN pool_keys k ON k.id=b.pool_key_id
        WHERE a.url IS NULL AND a.next_attempt<=now() AND t.status='processing'
          AND a.upstream_id=t.upstream_task_id
        ORDER BY a.next_attempt LIMIT 1 FOR UPDATE OF a SKIP LOCKED
    """).fetchone()
    if row is None:
        return False
    task, uid, owner, credential = row
    try:
        url = archive(uid, owner, credential)
    except Exception as error:
        print("transfer failed", task, type(error).__name__)
        db.execute("UPDATE tumei_video_archives SET next_attempt=now()+interval '45 seconds' WHERE task_id=%s", (task,))
    else:
        db.execute("UPDATE tumei_video_archives SET url=%s WHERE task_id=%s", (url, task))
        print("archived", task)
    return True


if __name__ == "__main__":
    with psycopg.connect() as db:
        while True:
            with db.transaction():
                busy = run_one(db)
            if not busy:
                time.sleep(3)
