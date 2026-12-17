# Security

Report vulnerabilities privately to [security@dokedu.com](mailto:security@dokedu.com).
Include the Gongoscript commit, Go version, operating system, and a small
example that shows what happened. Remove credentials and customer data.
Please keep vulnerability details out of public issues and pull requests.

## Running untrusted scripts

Gongoscript is experimental and hasn't been audited as a security boundary.
For untrusted code, run the interpreter in an isolated process with OS limits
on CPU, memory, filesystem access and networking. The VM's allocation counter
estimates work and doesn't cap process memory.

Host callbacks run with the Go application's privileges. Validate arguments
and authorize each operation in the host, including requests returned by
`Eval` and `ResumeWith`. A request ID identifies a call; it grants no access.

## Handling snapshots

Snapshots contain source code, arguments and live program data. Treat them
as sensitive. Only pass trusted bytes to `RestoreSession`, `Resume` and the worker client.
The checksum detects corruption, but anyone who changes a snapshot can
recompute it. Keep snapshots in trusted storage and verify ownership before
resuming a workflow.
