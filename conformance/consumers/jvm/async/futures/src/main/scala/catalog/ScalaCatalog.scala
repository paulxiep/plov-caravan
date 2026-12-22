package catalog

import caravan.rpc.CallContext
import scala.concurrent.{ExecutionContext, Future}
import scala.jdk.CollectionConverters.*
import scala.jdk.FutureConverters.*

/** A book in this application's own types: a subtitle that may be missing is an `Option`. */
final case class Title(id: String, title: String, subtitle: Option[String], cover: Seq[Byte])

/** The generated caller view behind Scala's types: `asScala` on each call, and the collection converters. */
final class ScalaCatalog(catalog: Catalog)(using ExecutionContext):
  private val ctx = CallContext.background()

  def add(book: Title): Future[Unit] =
    val sent = Catalog.Book(book.cover.toArray[Byte], book.id, book.subtitle.orNull, book.title)
    catalog.add(ctx, Catalog.AddArgs.of(sent)).asScala.map(_ => ())

  /** A generated struct is a Java record, which Scala matches by its components, in the record's order. */
  def find(ids: List[String]): Future[List[Title]] =
    catalog.find(ctx, Catalog.FindArgs.of(ids.asJava)).asScala.map(_.asScala.toList.map {
      case Catalog.Book(cover, id, subtitle, title) => Title(id, title, Option(subtitle), cover.toSeq)
    })

  def restock(copies: Map[String, Long]): Future[Map[String, Long]] =
    val sent = copies.map((id, n) => id -> Long.box(n)).asJava
    catalog.restock(ctx, Catalog.RestockArgs.of(sent)).asScala.map(_.asScala.view.mapValues(_.longValue).toMap)
