# Task Queue System Node.js SDK

Build the local package with `npm ci && npm run build` from this directory.

```typescript
import { TaskQueueClient } from '@fewzfewz/taskqueue-client';

const client = new TaskQueueClient({ baseURL: 'https://queue.example.com', apiKey: 'YOUR_SCOPED_KEY' });
const job = await client.submit({ type: 'email', payload: { to: 'user@example.com' } });
console.log(await client.getStatus(job.id));
```

Use `jobs:write` to submit and `jobs:read` to inspect jobs. The package also
exports `TaskQueueWorker` for HTTP-based external handlers.
