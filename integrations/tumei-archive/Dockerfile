FROM python:3.12-slim
RUN pip install --no-cache-dir "psycopg[binary]==3.2.9" boto3==1.38.46 requests==2.32.5
COPY archive.py /app/archive.py
CMD ["python","-u","/app/archive.py"]
