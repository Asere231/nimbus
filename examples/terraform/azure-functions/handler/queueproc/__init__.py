"""A queue-triggered function: the shape of TutorLive's and NovaBank's batch.

Like the timer beside it, this is built on STORAGE rather than on HTTP:
the host's queue listener polls `nimbus-jobs` through the account named by
AzureWebJobsStorage, takes a message, runs this, and deletes the message
when it returns. A failure here would be retried and eventually moved to
`nimbus-jobs-poison` -- the host's own convention, which Nimbus does not
need to know about because it is ordinary queue traffic.

So running at all proves Get Messages, Delete Message and the base64
message encoding the host defaults to, none of which an HTTP trigger or a
timer touches. `enqueue` is what puts the message there.
"""

import logging

import azure.functions as func


def main(msg: func.QueueMessage) -> None:
    # WARNING so it survives the host's default log level, as the timer's
    # does: at info this line is filtered out and a function that ran
    # looks exactly like one that never fired.
    logging.warning("NIMBUS-QUEUE-FIRED body=%s", msg.get_body().decode("utf-8"))
