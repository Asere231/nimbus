"""Put a message on a queue, so the queue trigger beside it has work.

This exists to drive `queueproc`, and it is an HTTP function with a queue
OUTPUT BINDING rather than a script that calls Put Message itself, on
purpose: the Functions host writes the message with its own storage
client, through the same AzureWebJobsStorage connection the trigger reads
from, and creates the queue if it is not there yet. So a single curl
exercises both halves of a queue -- a write by a real Azure SDK and a
read by a real listener -- with no signing code in the example or in CI.

The body becomes the message verbatim. The host base64-encodes it on the
way in, which is the default for a Functions queue, and decodes it on the
way out; `queueproc` printing the same text back is what proves both.
"""

import azure.functions as func


def main(req: func.HttpRequest, msg: func.Out[str]) -> func.HttpResponse:
    body = req.get_body().decode("utf-8") or "empty"
    msg.set(body)
    return func.HttpResponse(f"queued {body}", status_code=202)
