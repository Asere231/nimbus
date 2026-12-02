"""A timer-triggered function, which is a distributed lock in disguise.

An HTTP trigger needs no storage at all. A timer one does, and not
incidentally: it must fire ONCE however many host instances are running,
so before this listener will start the host takes a LEASE on a blob under
`azure-webjobs-hosts/locks/` in the account named by
`AzureWebJobsStorage`. That is the whole reason Nimbus implements blob
leases -- without them the listener reported

    The listener for function 'Functions.ticker' was unable to start.
     ---> Azure.RequestFailedException: Unsupported blob operation.
         at Azure.Storage.Blobs.BlobRestClient.AcquireLeaseAsync

naming the HTTP verb rather than the lock.

So this function is small on purpose: the interesting part is not what it
does but that it runs at all, because running proves the lease, the
connection string azurerm composed, and the extension bundle the image
already ships -- three things an HTTP trigger never touches.

Ten seconds is far faster than anything real, and deliberately: a
schedule somebody is watching has to fire while they are still watching,
and CI cannot wait five minutes to find out whether a lock works.

The `extensionBundle` in host.json is what makes this offline. A timer is
not built into the host -- it comes from the Timer extension -- and the
host would normally DOWNLOAD the bundle on first start. The image ships
one at /FuncExtensionBundles, so declaring it is enough and nothing
reaches the network.
"""

import logging


def main(timer) -> None:
    # WARNING rather than info so it survives the host's default log
    # level: an info line here is filtered out and the function looks
    # like it never ran.
    logging.warning("NIMBUS-TIMER-FIRED past_due=%s", timer.past_due)
