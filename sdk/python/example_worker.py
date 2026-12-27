from taskqueue import TaskQueueWorker
import os

def process_ml_inference(payload):
    """A simulated Python Machine Learning task."""
    text = payload.get("text", "")
    print(f"Running ML inference on: {text}")
    
    # Simulate heavy Python logic (numpy, pandas, pytorch, etc.)
    return {
        "sentiment": "positive",
        "confidence": 0.98,
        "input": text
    }

def main():
    # Create the Python worker server
    token = os.environ["TASK_QUEUE_DISPATCH_TOKEN"]
    worker = TaskQueueWorker(port=5050, dispatch_token=token)
    
    # Register the ML function. 
    # When the Go engine sends a job to /ml_inference, this runs.
    worker.register_handler("ml_inference", process_ml_inference)
    worker.register_with_server(
        os.environ["TASK_QUEUE_URL"],
        "ml_inference",
        os.environ["TASK_QUEUE_WORKER_URL"],
        os.environ["TASK_QUEUE_ADMIN_API_KEY"],
    )
    
    # Start listening for jobs
    worker.start()

if __name__ == "__main__":
    main()
