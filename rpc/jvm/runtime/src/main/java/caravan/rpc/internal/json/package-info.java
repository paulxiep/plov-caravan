/**
 * The SDK's own JSON codec: one reader, one writer and one number text, built to Caravan's rules
 * and the same on every JDK from 17 on.
 *
 * <ul>
 *   <li>{@link caravan.rpc.internal.json.JsonReader} parses bytes into a lossless, positioned tree
 *       ({@link caravan.rpc.internal.json.JsonNode}) and decides syntax: UTF-8, one value, depth.
 *   <li>{@link caravan.rpc.internal.json.JsonRules} finds a repeated name or half of a surrogate
 *       pair; {@link caravan.rpc.internal.json.RequestEnvelope} says whether a request's fault is
 *       in the body (step 6) or in its arguments (step 7).
 *   <li>{@link caravan.rpc.internal.json.JsonWriter} writes a {@link
 *       caravan.rpc.json.JsonValue} and refuses what breaks a rule.
 *   <li>{@link caravan.rpc.internal.json.NumberText} spells a double as ECMAScript does, with
 *       shortest digits found by {@link java.math.BigDecimal}, and reads a token as the nearest
 *       double.
 * </ul>
 *
 * <p>The package is public so that the SDK's other parts (the description reader, the generator
 * and the code it generates) can use it. It is not an API for applications and carries no
 * compatibility promise.
 */
package caravan.rpc.internal.json;
