/**
 * Interface descriptions ({@code wire/interface.md}): an immutable model ({@link
 * caravan.rpc.description.Description} and its parts), and {@link
 * caravan.rpc.description.Descriptions}, which reads a file's bytes into the model or refuses them
 * with one {@link caravan.rpc.description.Diagnostic}, formats a file into its one byte form,
 * writes a model as that form, and computes the digest. {@link caravan.rpc.description.Names}
 * gives the camelCase form of a name.
 *
 * <p>The generator and the runtime read descriptions through this package; applications normally
 * use the code generated from a description instead.
 */
package caravan.rpc.description;
