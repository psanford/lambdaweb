// Lambda Web Functions only support nodejs24.x. Replace the node process
// with our Go binary, which must be named bootstrap.
//
// The node runtime has already called /2025-09-01/load by the time this
// runs, and that response is the only place the function name and
// revision show up. Pass them along since they aren't in the environment.
const path = require("path");

const bin = path.join(__dirname, "bootstrap");
const env = { ...process.env };
const load = globalThis.awsLambdaInternal?.loadResponse;
if (load?.functionName) env.AWS_LAMBDA_FUNCTION_NAME = load.functionName;
if (load?.functionVersion) env.AWS_LAMBDA_FUNCTION_VERSION = load.functionVersion;
process.execve(bin, [bin], env);
