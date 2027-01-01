"""Puts the dumps in /dumps into the bucket, encrypted with our key (SSE-C), then tells the metrics store. dump.yaml runs it."""
import base64
import datetime
import os
import pathlib
import urllib.request

import boto3
from botocore.config import Config

s3 = boto3.client("s3", endpoint_url=os.environ["ENDPOINT"], region_name=os.environ["REGION"], aws_access_key_id=os.environ["ACCESS_KEY_ID"],
                  aws_secret_access_key=os.environ["ACCESS_SECRET_KEY"],
                  config=Config(request_checksum_calculation="when_required", response_checksum_validation="when_required"))
key = {"SSECustomerAlgorithm": "AES256", "SSECustomerKey": base64.b64decode(os.environ["ENCRYPTION_KEY"])}
now = datetime.datetime.now(datetime.UTC)
for file in sorted(pathlib.Path("/dumps").glob("*.dump")):
    # A new name each time: the lock refuses to overwrite.
    name = f"dumps/{now:%Y%m%dT%H%M%SZ}/{file.name}"
    s3.upload_file(str(file), os.environ["BUCKET"], name, ExtraArgs=key)
    size = s3.head_object(Bucket=os.environ["BUCKET"], Key=name, **key)["ContentLength"]
    if size != file.stat().st_size:
        raise SystemExit(f"{name} has {size} bytes, not {file.stat().st_size}")
    print(name, size)
line = f"aethyrwatch_database_dump_timestamp_seconds {int(now.timestamp())}\n".encode()
urllib.request.urlopen("http://victoria-metrics.monitoring.svc.cluster.local:8428/api/v1/import/prometheus", line, timeout=30).close()
