package catalog

import caravan.rpc.CallContext
import java.util.concurrent.CompletionStage
import scala.collection.concurrent.TrieMap
import scala.concurrent.{ExecutionContext, Future}
import scala.jdk.CollectionConverters.*
import scala.jdk.FutureConverters.*

/**
 * A provider of Catalog written with Scala's own futures and collections: each method is a `Future`, handed to the SDK
 * with `asJava`. What the future fails with is the call's error.
 */
final class FutureCatalog(using ExecutionContext) extends Catalog.Provider:
  private val books = TrieMap[String, Catalog.Book]()
  private val copies = TrieMap[String, Long]()

  override def add(ctx: CallContext, args: Catalog.AddInput): CompletionStage[Void] =
    val answer = Future {
      books.putIfAbsent(args.book().id(), args.book()).foreach { listed =>
        throw Catalog.AlreadyListed(s"${listed.id()} is listed", Catalog.Listing(listed.title()))
      }
    }
    // A method that returns nothing answers null, the one value of Void.
    answer.map[Void](_ => null).asJava

  override def find(ctx: CallContext, args: Catalog.FindInput): CompletionStage[java.util.List[Catalog.Book]] =
    Future(args.ids().asScala.flatMap(books.get).toList.asJava).asJava

  /** Adds copies and answers how many there are now; the same names, Scala's `Long` boxed as the Java map holds it. */
  override def restock(ctx: CallContext, args: Catalog.RestockInput): CompletionStage[java.util.Map[String, java.lang.Long]] =
    Future {
      val added = args.copies().asScala.view.mapValues(_.longValue).toMap
      added.values.find(_ < 0).foreach(n => throw IllegalArgumentException(s"$n copies"))
      added.map((id, n) => id -> Long.box(copies.updateWith(id)(had => Some(had.getOrElse(0L) + n)).get)).asJava
    }.asJava
