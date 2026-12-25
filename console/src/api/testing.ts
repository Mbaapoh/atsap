// Test-only helpers that need the protobuf runtime. Tests outside src/api
// must not import @bufbuild directly (adapter boundary rule), so they build
// Connect error details through here instead.
import { create, toBinary, type DescMessage, type MessageInitShape } from "@bufbuild/protobuf";
import { base64Encode } from "@bufbuild/protobuf/wire";

// errorDetail encodes one Connect error detail the way the server's JSON
// error body carries it: the message's full type name and its binary
// encoding as unpadded standard base64.
export function errorDetail<Desc extends DescMessage>(schema: Desc, init: MessageInitShape<Desc>): { type: string; value: string } {
  return { type: schema.typeName, value: base64Encode(toBinary(schema, create(schema, init)), "std_raw") };
}
