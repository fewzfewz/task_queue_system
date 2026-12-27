import { TaskQueueWorker } from './TaskQueueWorker';

const worker = new TaskQueueWorker(5060, process.env.TASK_QUEUE_DISPATCH_TOKEN || '');

worker.registerHandler('generate_report', async (payload: any) => {
    console.log("Generating report for:", payload.companyId);
    
    // Simulate async DB queries, PDF generation, etc.
    return new Promise((resolve) => {
        setTimeout(() => {
            resolve({
                reportUrl: "https://reports.example.com/123.pdf",
                pages: 42
            });
        }, 1000);
    });
});

worker.start();
worker.registerWithServer(
    process.env.TASK_QUEUE_URL || 'http://localhost:8080',
    'generate_report',
    process.env.TASK_QUEUE_WORKER_URL || 'http://localhost:5060/generate_report',
    process.env.TASK_QUEUE_ADMIN_API_KEY || '',
).catch((error) => {
    console.error('Worker registration failed:', error);
    process.exitCode = 1;
});
