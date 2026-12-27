import * as http from 'http';
import * as crypto from 'crypto';
import { TaskQueueClient } from './TaskQueueClient';

export * from './TaskQueueClient';

type JobHandler = (payload: any) => Promise<any>;

export class TaskQueueWorker {
    private port: number;
    private dispatchToken: string;
    private handlers: Map<string, JobHandler> = new Map();

    constructor(port: number = 5000, dispatchToken: string = '') {
        this.port = port;
        this.dispatchToken = dispatchToken;
    }

    public registerHandler(jobType: string, handler: JobHandler) {
        this.handlers.set(jobType, handler);
        console.log(`[INFO] Registered handler for job type: ${jobType}`);
    }

    public registerWithServer(serverURL: string, jobType: string, myURL: string, adminApiKey: string) {
        if (!this.dispatchToken) throw new Error('dispatchToken is required for external worker registration');
        if (!this.handlers.has(jobType)) throw new Error(`No handler registered for ${jobType}`);
        const client = new TaskQueueClient({ baseURL: serverURL, apiKey: adminApiKey });
        return client.registerExternalWorker(jobType, myURL, this.dispatchToken);
    }

    public start() {
        const server = http.createServer((req, res) => {
            if (req.method === 'POST' || req.method === 'GET') {
                if (this.dispatchToken) {
                    const received = req.headers['x-task-queue-dispatch-token'];
                    const actual = Buffer.from(typeof received === 'string' ? received : '');
                    const expected = Buffer.from(this.dispatchToken);
                    if (actual.length !== expected.length || !crypto.timingSafeEqual(actual, expected)) {
                        res.writeHead(401);
                        res.end('Invalid dispatch token');
                        return;
                    }
                }
                const jobType = req.url ? req.url.split('?')[0].replace(/^\//, '') : '';
                if (req.method === 'GET') {
                    if (!this.handlers.has(jobType)) {
                        res.writeHead(404);
                        res.end('No handler registered for this job type');
                        return;
                    }
                    res.writeHead(200, { 'Content-Type': 'application/json' });
                    res.end(JSON.stringify({ status: 'ok' }));
                    return;
                }
                let body = '';
                req.on('data', chunk => {
                    body += chunk.toString();
                });
                
                req.on('end', async () => {
                    const jobId = req.headers['x-task-queue-job-id'] || 'unknown';
                    const handler = this.handlers.get(jobType);
                    if (!handler) {
                        res.writeHead(404);
                        res.end('No handler registered for this job type');
                        return;
                    }

                    console.log(`[INFO] Processing job ${jobId} of type ${jobType}`);
                    try {
                        const payload = JSON.parse(body);
                        const result = await handler(payload);
                        
                        res.writeHead(200, { 'Content-Type': 'application/json' });
                        res.end(JSON.stringify({ result, status: "success" }));
                        console.log(`[INFO] Successfully processed job ${jobId}`);
                    } catch (error: any) {
                        console.error(`[ERROR] processing job ${jobId}:`, error);
                        res.writeHead(500, { 'Content-Type': 'application/json' });
                        res.end(JSON.stringify({ error: error.message }));
                    }
                });
            } else {
                res.writeHead(405);
                res.end('Method Not Allowed');
            }
        });

        server.listen(this.port, () => {
            console.log(`[INFO] TypeScript Task Queue Worker listening on port ${this.port}...`);
        });
    }
}
