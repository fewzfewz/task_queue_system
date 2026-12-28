# Task Queue System Python SDK

Install the local package with `python -m pip install ./sdk/python`.

```python
import taskqueue

client = taskqueue.Client("https://queue.example.com", api_key="YOUR_SCOPED_KEY")
job = client.submit("email", {"to": "user@example.com"})
print(client.get_status(job["id"]))
```

Use `jobs:write` to submit and `jobs:read` to inspect jobs. For the external
worker helper, see `example_worker.py` and the [SDK guide](../README.md).
