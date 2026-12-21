/**
 * The value codec: values of the description's type model to Wire 2 JSON and back, for the code a
 * generated file holds.
 *
 * <p>A generated file holds no encoding code of its own. It gives its handle its {@link
 * java.lang.invoke.MethodHandles.Lookup} and its classes in the description's order (each method's
 * arguments, then each named type, then each declared error); {@link
 * caravan.rpc.internal.codec.WagonCodec} walks the description, binds each type to its class by
 * position and checks every match (record components, enum values, error constructors) when the
 * file is first used, so a file that does not match its description is refused at once. {@link
 * caravan.rpc.internal.codec.MethodCodec} encodes a request from a {@code <Method>Args} record,
 * decodes one into it, and does the same for a result; {@link
 * caravan.rpc.internal.codec.RawJson} carries JSON of no declared type.
 *
 * <p>The package is public so that the SDK's other parts can use it. It is not an API for
 * applications and carries no compatibility promise.
 */
package caravan.rpc.internal.codec;
